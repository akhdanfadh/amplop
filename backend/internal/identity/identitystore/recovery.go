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
	"amplop/internal/infra/postgres/attemptstore"
	"amplop/internal/util/memberid"
)

const (
	adminRecoveredAction     = "admin-recovered"
	systemEmailRemovedAction = "system-email-removed"
)

// UpdateRecovery replaces credentials, which ends the password's expiry, and
// clears authentication data together, and saves the recovery notice for the
// worker in the same transaction, so both commit or neither does. The callback
// sees the current account under the same lock as TOTP writes. With
// [recovery.Options.RemoveSystemEmail] the transaction also removes the system
// email settings, which it returns, the counted test messages, and every
// account's reset links.
func (db *DB) UpdateRecovery(ctx context.Context, userID memberid.ID, options recovery.Options, update func(account.User) (recovery.Change, error)) (*recovery.RemovedSystemEmail, error) {
	var removed *recovery.RemovedSystemEmail
	err := pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the count of test messages, then, as a save does, the settings,
		// both before the user, as the lock order asks. A test message or a save
		// that holds its lock first is removed below, and one from the recovered
		// account that waits for it finds its session ended.
		if options.RemoveSystemEmail {
			if err := attemptstore.LockLimit(ctx, tx, attemptstore.TestMessage); err != nil {
				return err
			}
			if err := queries.LockSystemEmail(ctx); err != nil {
				return fmt.Errorf("lock system email: %w", err)
			}
		}

		// 2. Lock the user, as a sign-in and every two-factor write do. A sign-in
		// saves its session under this lock too, so one that verified the old
		// password either ends before this recovery, which deletes its session, or
		// waits and reads the new hash, which a new salt makes differ even when the
		// password is the same.
		user, err := lockUser(ctx, queries, userID)
		if err != nil {
			return err
		}

		change, err := update(user.User)
		if err != nil {
			return err
		}

		// 3. Replace the password and clear every other way in.
		if err := queries.UpdateUserPassword(ctx, sqlc.UpdateUserPasswordParams{UserID: userID.Int64(), PasswordHash: change.PasswordHash.Reveal()}); err != nil {
			return fmt.Errorf("replace recovery password: %w", err)
		}
		// No secret is decrypted.
		if err := removeTOTP(ctx, queries, userID); err != nil {
			return fmt.Errorf("remove recovery factor: %w", err)
		}
		if err := attemptstore.DeleteBySubject(ctx, tx, attemptstore.TOTP, attemptstore.MemberSubject(userID)); err != nil {
			return fmt.Errorf("clear recovery TOTP attempts: %w", err)
		}
		// A link sent before recovery could otherwise set a password the
		// operator did not choose.
		if _, err := queries.DeleteUserPasswordResetLinks(ctx, userID.Int64()); err != nil {
			return fmt.Errorf("delete recovery reset links: %w", err)
		}
		if options.RemoveSystemEmail {
			if removed, err = removeSystemEmail(ctx, queries); err != nil {
				return err
			}
			// The administrator must test the settings they put back, which a limit
			// that is used up would refuse for up to a day.
			if err := attemptstore.DeleteByLimit(ctx, tx, attemptstore.TestMessage); err != nil {
				return err
			}
		}
		// Last of the member's rows, as endSignIns asks.
		if err := endSignIns(ctx, tx, userID, user.Email); err != nil {
			return fmt.Errorf("end recovery sign-ins: %w", err)
		}

		// 4. Record the recovery. The notice reports the event's time.
		id := userID.Int64()
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, adminRecoveredAction, nil, &id); err != nil {
			return fmt.Errorf("record administrator recovery: %w", err)
		}
		// The host operator is no member, and the settings are no one's account.
		if removed != nil {
			if err := postgres.InsertAuditEvent(ctx, tx, change.At, systemEmailRemovedAction, nil, nil); err != nil {
				return fmt.Errorf("record system email removal: %w", err)
			}
		}

		// 5. Save the notice in this transaction, so it commits or rolls back with the
		// recovery.
		if err := db.jobs.EnqueueRecoveryNotice(ctx, tx, userID, change.At); err != nil {
			return fmt.Errorf("save recovery notice: %w", err)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return removed, nil
}

// removeSystemEmail deletes the system email settings, under
// LockSystemEmail, and every account's password reset links, since whoever
// saved the settings may hold a link for each. It returns the settings, nil when
// none were saved.
func removeSystemEmail(ctx context.Context, queries *sqlc.Queries) (*recovery.RemovedSystemEmail, error) {
	var removed *recovery.RemovedSystemEmail
	row, err := queries.DeleteSystemEmail(ctx)
	switch {
	case errors.Is(err, pgx.ErrNoRows):
	case err != nil:
		return nil, fmt.Errorf("remove system email: %w", err)
	default:
		removed = &recovery.RemovedSystemEmail{
			Server:      systemEmailServer(row.Host, row.Port, row.Security, row.Username),
			FromAddress: row.FromAddress,
			FromName:    row.FromName,
		}
	}

	// Lock the links first: a job that has saved one for another account, but not
	// committed it, is waited for, so the delete finds it. A job that comes later
	// waits for this transaction, and then finds no settings to send with.
	if err := queries.LockPasswordResetLinks(ctx); err != nil {
		return nil, fmt.Errorf("lock reset links: %w", err)
	}
	if err := queries.DeletePasswordResetLinks(ctx); err != nil {
		return nil, fmt.Errorf("delete every reset link: %w", err)
	}
	return removed, nil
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

// ListActiveAdministrators returns the IDs of the active administrators,
// oldest first.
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
