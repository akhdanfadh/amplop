package identitystore

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/maintenance"
	"amplop/internal/infra/postgres"
	"amplop/internal/util/memberid"
)

const (
	maintenanceStartedAction = "maintenance-started"
	maintenanceEndedAction   = "maintenance-ended"
)

// ReadMaintenance implements [maintenance.Storage.ReadMaintenance].
func (db *DB) ReadMaintenance(ctx context.Context) (maintenance.State, error) {
	row, err := sqlc.New(db.pool).ReadMaintenance(ctx)
	if err != nil {
		return maintenance.State{}, fmt.Errorf("read maintenance: %w", err)
	}
	return maintenanceState(row.Active, row.Reason), nil
}

// UpdateMaintenance implements [maintenance.Storage.UpdateMaintenance].
func (db *DB) UpdateMaintenance(ctx context.Context, actorID memberid.ID, update func(maintenance.State) maintenance.Change) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// Lock the row before update reads it, so of two that change it the
		// same way the second waits, finds it done, and records nothing.
		row, err := queries.LockMaintenance(ctx)
		if err != nil {
			return fmt.Errorf("lock maintenance: %w", err)
		}
		change := update(maintenanceState(row.Active, row.Reason))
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
		default:
			return fmt.Errorf("unknown maintenance action %q", change.Action)
		}
		if err := queries.SaveMaintenance(ctx, next); err != nil {
			return fmt.Errorf("save maintenance: %w", err)
		}

		// The event names only the actor: no account is affected. The host
		// operator is no account.
		var actor *int64
		if actorID != (memberid.ID{}) {
			id := actorID.Int64()
			actor = &id
		}
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, action, actor, nil); err != nil {
			return fmt.Errorf("record maintenance: %w", err)
		}
		return nil
	})
}

// StartMaintenanceAfterRestore puts amplop under maintenance in tx, the
// transaction that ends a restore, with the restore as its reason, whatever the
// backup held. It records no event of its own: database-restored says it.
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
