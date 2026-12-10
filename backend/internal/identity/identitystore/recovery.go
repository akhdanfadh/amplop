package identitystore

import (
	"context"
	"errors"
	"fmt"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/recovery"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

const adminRecoveredAction = "admin-recovered"

// UpdateRecovery replaces credentials and clears authentication data
// together, and saves the recovery notice for the worker in the same
// transaction, so both commit or neither does. The callback sees the
// current account under the same lock as TOTP writes.
func (db *DB) UpdateRecovery(ctx context.Context, member memberid.ID, update func(account.User) (recovery.Change, error)) error {
	userID := member.Int64()
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the user, as TOTP writes do.
		row, err := queries.LockRecoveryUser(ctx, userID)
		if errors.Is(err, pgx.ErrNoRows) {
			return account.ErrUserNotFound
		}
		if err != nil {
			return fmt.Errorf("lock recovery owner: %w", err)
		}

		// 2. Let update check the account and return the new hash.
		change, err := update(account.User{ID: memberid.From(row.ID), Email: row.Email, Role: account.Role(row.Role)})
		if err != nil {
			return err
		}

		// 3. Replace the password and clear every other way in.
		if err := queries.UpdateUserPassword(ctx, sqlc.UpdateUserPasswordParams{UserID: userID, PasswordHash: change.PasswordHash.Reveal()}); err != nil {
			return fmt.Errorf("replace recovery password: %w", err)
		}
		// Removing the factor cascades to backup codes, without decrypting secrets.
		if _, err := queries.DeleteRecoveryUserTOTP(ctx, userID); err != nil {
			return fmt.Errorf("remove recovery factor: %w", err)
		}
		if _, err := queries.DeleteRecoverySessions(ctx, userID); err != nil {
			return fmt.Errorf("end recovery sessions: %w", err)
		}
		if _, err := queries.DeleteUserSignInChallenges(ctx, userID); err != nil {
			return fmt.Errorf("remove recovery challenges: %w", err)
		}
		if _, err := queries.DeleteRecoveryTOTPAttempts(ctx, userID); err != nil {
			return fmt.Errorf("clear recovery TOTP attempts: %w", err)
		}
		// Saved emails and throttle keys share emailaddress.Parse's form.
		if _, err := queries.DeleteRecoverySignInAttempts(ctx, &row.Email); err != nil {
			return fmt.Errorf("clear recovery sign-in attempts: %w", err)
		}
		// A link sent before recovery could otherwise set a password the
		// operator did not choose, before the administrator enrolls TOTP.
		if _, err := queries.DeleteUserPasswordResetLinks(ctx, userID); err != nil {
			return fmt.Errorf("delete recovery reset links: %w", err)
		}

		// 4. Record the event; the notice reports its time.
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, adminRecoveredAction, nil, &userID); err != nil {
			return fmt.Errorf("record administrator recovery: %w", err)
		}

		// 5. Save the notice in this transaction, so it commits or rolls back with
		// the recovery.
		if err := db.jobs.EnqueueRecoveryNotice(ctx, tx, member, change.At); err != nil {
			return fmt.Errorf("save recovery notice: %w", err)
		}
		return nil
	})
}

// ReadRecoveryNotice implements the recovery notice's storage: the current
// email of the user with recipientID and whether they are active, and the
// email of the user with recoveredID, empty when that user is gone. A
// missing recipient returns [account.ErrUserNotFound].
func (db *DB) ReadRecoveryNotice(ctx context.Context, recoveredID, recipientID memberid.ID) (recovery.NoticeState, error) {
	row, err := sqlc.New(db.pool).ReadRecoveryNotice(ctx, sqlc.ReadRecoveryNoticeParams{RecoveredID: recoveredID.Int64(), RecipientID: recipientID.Int64()})
	if errors.Is(err, pgx.ErrNoRows) {
		return recovery.NoticeState{}, account.ErrUserNotFound
	}
	if err != nil {
		return recovery.NoticeState{}, fmt.Errorf("read recovery notice: %w", err)
	}
	state := recovery.NoticeState{RecipientEmail: row.RecipientEmail, RecipientActive: row.RecipientActive}
	if row.RecoveredEmail != nil {
		state.RecoveredEmail = *row.RecoveredEmail
	}
	return state, nil
}

// ListActiveAdministrators implements the recovery notice's storage: the
// IDs of the administrators that are not deactivated, oldest first.
func (db *DB) ListActiveAdministrators(ctx context.Context) ([]memberid.ID, error) {
	ids, err := sqlc.New(db.pool).ListActiveAdministrators(ctx)
	if err != nil {
		return nil, fmt.Errorf("list active administrators: %w", err)
	}
	admins := make([]memberid.ID, 0, len(ids))
	for _, id := range ids {
		admins = append(admins, memberid.From(id))
	}
	return admins, nil
}
