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

const maintenanceEndedAction = "maintenance-ended"

// ReadMaintenance implements [maintenance.Storage.ReadMaintenance].
func (db *DB) ReadMaintenance(ctx context.Context) (bool, error) {
	active, err := sqlc.New(db.pool).ReadMaintenance(ctx)
	if err != nil {
		return false, fmt.Errorf("read maintenance: %w", err)
	}
	return active, nil
}

// UpdateMaintenance implements [maintenance.Storage.UpdateMaintenance].
func (db *DB) UpdateMaintenance(ctx context.Context, actorID memberid.ID, update func(active bool) (maintenance.Change, error)) error {
	return pgx.BeginTxFunc(ctx, db.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// Lock the row before update reads it, so of two that end maintenance
		// the second waits, finds it ended, and records nothing.
		active, err := queries.LockMaintenance(ctx)
		if err != nil {
			return fmt.Errorf("lock maintenance: %w", err)
		}
		change, err := update(active)
		if err != nil {
			return err
		}
		switch change.Action {
		case maintenance.ActionKeep:
			return nil
		case maintenance.ActionEnd:
		default:
			return fmt.Errorf("unknown maintenance action %q", change.Action)
		}
		if err := queries.SaveMaintenance(ctx, false); err != nil {
			return fmt.Errorf("save maintenance: %w", err)
		}

		// The event names only the actor: no account is affected. The host
		// operator is no account.
		var actor *int64
		if actorID != (memberid.ID{}) {
			id := actorID.Int64()
			actor = &id
		}
		if err := postgres.InsertAuditEvent(ctx, tx, change.At, maintenanceEndedAction, actor, nil); err != nil {
			return fmt.Errorf("record maintenance: %w", err)
		}
		return nil
	})
}

// StartMaintenanceAfterRestore puts amplop under maintenance in tx, the
// transaction that ends a restore, whatever the backup held. It records no
// event of its own: database-restored says it.
func StartMaintenanceAfterRestore(ctx context.Context, tx pgx.Tx) error {
	return sqlc.New(tx).SaveMaintenance(ctx, true)
}
