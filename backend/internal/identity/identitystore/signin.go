package identitystore

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/memberid"
)

// StartSignIn saves the session or the TOTP challenge update returns for
// userID, in one transaction. It returns [account.ErrUserNotFound] when the
// user does not exist.
func (db *DB) StartSignIn(ctx context.Context, userID memberid.ID, update func(session.SignInState) (session.SignInChange, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member, so the sign-in waits for a recovery, a password
		// reset, a deactivation and an enrollment's finish.
		user, err := lockUser(ctx, queries, userID)
		if err != nil {
			return err
		}

		// 2. Read the password hash and the factor as the lock holds them, and
		// let update decide.
		hash, err := queries.ReadUserPasswordHash(ctx, userID.Int64())
		if err != nil {
			return fmt.Errorf("read password hash: %w", err)
		}
		factor, err := readTOTP(ctx, queries, userID.Int64())
		if err != nil {
			return err
		}
		next, err := update(session.SignInState{
			PasswordHash: passwordhash.From(hash), Role: user.Role, Factor: factor, Deactivated: user.DeactivatedAt != nil,
		})
		if err != nil {
			return err
		}

		// 3. Delete the member's expired challenges. No limit counts a sign-in
		// with the right password, so this delete is what keeps the table small
		// however often someone signs in (#24 tracks a limit).
		if err := queries.DeleteUserExpiredSignInChallenges(ctx, sqlc.DeleteUserExpiredSignInChallengesParams{UserID: userID.Int64(), Cutoff: next.Cutoff}); err != nil {
			return fmt.Errorf("prune sign-in challenges: %w", err)
		}

		// 4. Save the session, or the challenge for the code step.
		switch next.Step {
		case session.SignInStepComplete:
			if err := deleteUserExpiredSessions(ctx, queries, userID, next.Expiry); err != nil {
				return err
			}
			err = queries.InsertSession(ctx, insertSessionParams(userID, next.Session))
		case session.SignInStepTOTP:
			err = queries.InsertSignInChallenge(ctx, sqlc.InsertSignInChallengeParams{
				UserID: userID.Int64(), TokenHash: next.Challenge.TokenHash[:], ExpiresAt: next.Challenge.ExpiresAt,
			})
		}
		if err != nil {
			return fmt.Errorf("save sign-in proof: %w", err)
		}
		return nil
	})
}
