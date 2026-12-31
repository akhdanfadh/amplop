package identitystore

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/memberid"
)

// ReadRefusalFacts implements [session.Storage.ReadRefusalFacts].
func (db *DB) ReadRefusalFacts(ctx context.Context, since time.Time) (session.RefusalFacts, error) {
	row, err := sqlc.New(db.pool).ReadMaintenanceAndUserExpiry(ctx, &since)
	if err != nil {
		return session.RefusalFacts{}, fmt.Errorf("read maintenance and recent expiries: %w", err)
	}
	return session.RefusalFacts{UnderMaintenance: row.Active, RecentlyExpired: row.RecentlyExpired}, nil
}

// StartSignIn implements [session.Storage.StartSignIn].
func (db *DB) StartSignIn(ctx context.Context, userID memberid.ID, update func(session.SignInState) (session.SignInChange, error)) (int, error) {
	var ended int
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the member, so the sign-in waits for a recovery, a password
		// reset, a deactivation and an enrollment's finish.
		user, err := lockUser(ctx, queries, userID)
		if err != nil {
			return err
		}

		// 2. Read the password hash, its expiry, and the factor as the lock holds
		// them, and let update decide.
		password, err := queries.ReadUserPasswordHash(ctx, userID.Int64())
		if err != nil {
			return fmt.Errorf("read password hash: %w", err)
		}
		factor, err := readTOTP(ctx, queries, userID)
		if err != nil {
			return err
		}
		// Without a lock: see [maintenance.Service.CheckEnded].
		row, err := queries.ReadMaintenance(ctx)
		if err != nil {
			return fmt.Errorf("read maintenance: %w", err)
		}
		next, err := update(session.SignInState{
			PasswordHash: passwordhash.From(password.PasswordHash), PasswordExpired: password.PasswordExpiredAt != nil,
			Role: user.Role, Factor: factor, Deactivated: user.DeactivatedAt != nil,
			UnderMaintenance: row.Active,
		})
		if err != nil {
			return err
		}

		// Delete the member's expired challenges. No limit counts a sign-in with
		// the right password, so this delete is what keeps the table small however
		// often someone signs in: a challenge lives minutes.
		if err := queries.DeleteUserExpiredSignInChallenges(ctx, sqlc.DeleteUserExpiredSignInChallengesParams{UserID: userID.Int64(), Cutoff: next.Cutoff}); err != nil {
			return fmt.Errorf("prune sign-in challenges: %w", err)
		}

		switch next.Step {
		case session.SignInStepComplete:
			ended, err = saveSignInSession(ctx, queries, userID, next.Session, next.Expiry, next.Replaced)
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
	if err != nil {
		return 0, err
	}
	return ended, nil
}
