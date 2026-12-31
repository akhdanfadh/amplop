package identitystore

import (
	"context"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/maintenance"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

const (
	maintenanceStartedAction     = "maintenance-started"
	maintenanceEndedAction       = "maintenance-ended"
	memberPasswordsExpiredAction = "member-passwords-expired"
	passwordsKeptAction          = "passwords-kept"
	passwordsNotKeptAction       = "passwords-not-kept"
)

// ReadMaintenance implements [maintenance.Storage.ReadMaintenance].
func (db *DB) ReadMaintenance(ctx context.Context) (maintenance.State, error) {
	return readMaintenance(ctx, sqlc.New(db.pool))
}

// readMaintenance returns whether amplop is under maintenance, and why, without
// a lock.
func readMaintenance(ctx context.Context, queries *sqlc.Queries) (maintenance.State, error) {
	row, err := queries.ReadMaintenance(ctx)
	if err != nil {
		return maintenance.State{}, fmt.Errorf("read maintenance: %w", err)
	}
	return maintenanceState(row.Active, row.Reason), nil
}

// ReadMaintenanceDetails implements [maintenance.Storage.ReadMaintenanceDetails].
func (db *DB) ReadMaintenanceDetails(ctx context.Context) (maintenance.Details, error) {
	queries := sqlc.New(db.pool)
	row, err := queries.ReadMaintenanceRow(ctx)
	if err != nil {
		return maintenance.Details{}, fmt.Errorf("read maintenance: %w", err)
	}
	return readMaintenanceDetails(ctx, queries, db.pool, maintenanceState(row.Active, row.Reason), row.KeepPasswords)
}

// readMaintenanceDetails returns the row's state and keep with what its end
// depends on, read by queries and, for the database kit's part, on db.
func readMaintenanceDetails(ctx context.Context, queries *sqlc.Queries, db sqlc.DBTX, state maintenance.State, keep bool) (maintenance.Details, error) {
	stakes, err := queries.ReadUserPasswordStakes(ctx)
	if err != nil {
		return maintenance.Details{}, fmt.Errorf("read whose passwords an end decides on: %w", err)
	}
	settings, err := readSystemEmail(ctx, queries)
	if err != nil {
		return maintenance.Details{}, err
	}
	restoredAt, _, err := postgres.LastRestore(ctx, db)
	if err != nil {
		return maintenance.Details{}, fmt.Errorf("read the last restore: %w", err)
	}
	return maintenance.Details{
		State: state, KeepPasswords: keep,
		HasMembers: stakes.HasMembers, HasActiveMembers: stakes.HasActiveMembers, AdminExpired: stakes.AdminExpired,
		SystemEmail: settings, RestoredAt: restoredAt,
	}, nil
}

// UpdateMaintenance implements [maintenance.Storage.UpdateMaintenance].
func (db *DB) UpdateMaintenance(ctx context.Context, actorID memberid.ID, update func(maintenance.Details) (maintenance.Change, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Lock the row before update reads it, so of two that change it the
		// same way the second waits, finds it done, and records nothing.
		row, err := queries.LockMaintenance(ctx)
		if err != nil {
			return fmt.Errorf("lock maintenance: %w", err)
		}
		// The rest is not locked: a save, a test, or a change to a member that
		// commits meanwhile gives the result it would give just before or just
		// after this change.
		details, err := readMaintenanceDetails(ctx, queries, tx, maintenanceState(row.Active, row.Reason), row.KeepPasswords)
		if err != nil {
			return err
		}
		change, err := update(details)
		if err != nil {
			return err
		}
		var (
			next   sqlc.SaveMaintenanceParams // the zero value: no maintenance
			action string
		)
		switch change.Action {
		case maintenance.ActionKeep:
			return nil
		case maintenance.ActionStart:
			reason := string(maintenance.ReasonByHand)
			next, action = sqlc.SaveMaintenanceParams{Active: true, Reason: &reason}, maintenanceStartedAction
		case maintenance.ActionEnd:
			action = maintenanceEndedAction
		case maintenance.ActionChoosePasswords:
			reason := string(maintenance.ReasonRestore)
			next = sqlc.SaveMaintenanceParams{Active: true, Reason: &reason, KeepPasswords: change.KeepPasswords}
			action = passwordsNotKeptAction
			if change.KeepPasswords {
				action = passwordsKeptAction
			}
		default:
			return fmt.Errorf("unknown maintenance action %q", change.Action)
		}
		if err := queries.SaveMaintenance(ctx, next); err != nil {
			return fmt.Errorf("save maintenance: %w", err)
		}

		// 2. Record what happened. The events' foreign key reaches the
		// administrator's users row, which the lock order allows only before this
		// transaction writes users. They name only the actor: no account is
		// affected. The host operator is no account.
		var actor *int64
		if actorID != (memberid.ID{}) {
			id := actorID.Int64()
			actor = &id
		}
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, action, actor, nil); err != nil {
			return fmt.Errorf("record %s: %w", action, err)
		}
		if change.ExpirePasswords {
			if err := postgres.InsertAuditEvent(ctx, tx, change.At, memberPasswordsExpiredAction, actor, nil); err != nil {
				return fmt.Errorf("record the expiry of members' passwords: %w", err)
			}

			// 3. Write users after the events.
			if err := queries.ExpireMemberUserPasswords(ctx, &change.At); err != nil {
				return fmt.Errorf("expire members' passwords: %w", err)
			}
		}

		// 4. Save the emails last: who is emailed depends on the reason saved
		// above, and restore_notices comes after users in the lock order. The end
		// of maintenance started by hand says nothing of a restore.
		if change.Action == maintenance.ActionEnd && details.Reason == maintenance.ReasonRestore {
			return enqueueRestoreEmails(ctx, tx, db.jobs)
		}
		return nil
	})
}

// ExpireAdminUserPasswordsWithoutTOTP expires at restoredAt, in tx, the transaction that
// ends a restore, the password of an administrator with no confirmed factor.
func ExpireAdminUserPasswordsWithoutTOTP(ctx context.Context, tx pgx.Tx, restoredAt time.Time) error {
	return sqlc.New(tx).ExpireAdminUserPasswordsWithoutTOTP(ctx, &restoredAt)
}

// StartMaintenanceAfterRestore puts amplop under maintenance in tx, the
// transaction that ends a restore, with the restore as its reason, whatever the
// backup held, its choice about passwords included: members' old passwords
// stop unless someone chooses otherwise. It records no event of its own:
// database-restored says it.
func StartMaintenanceAfterRestore(ctx context.Context, tx pgx.Tx) error {
	reason := string(maintenance.ReasonRestore)
	return sqlc.New(tx).SaveMaintenance(ctx, sqlc.SaveMaintenanceParams{Active: true, Reason: &reason})
}

// maintenanceState returns the state that the columns active and reason hold;
// reason is nil while there is no maintenance.
func maintenanceState(active bool, reason *string) maintenance.State {
	state := maintenance.State{Active: active}
	if reason != nil {
		state.Reason = maintenance.Reason(*reason)
	}
	return state
}
