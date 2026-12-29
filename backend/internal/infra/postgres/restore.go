package postgres

import (
	"context"
	"fmt"
	"log/slog"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"amplop/internal/infra/postgres/sqlc"
)

// databaseRestoredAction is the audit event of a restore, which the check of
// audit_events names too.
const databaseRestoredAction = "database-restored"

// RecordRestore records at now that the database of pool was restored, so
// the next [Migrate] prepares it for use, and until then [Open] refuses it. A
// record that waits gets the time now: it may have come with the backup. It
// returns an error that says what to do for a database without the table of
// the record, e.g. an empty one: every backup of a released amplop has it.
func RecordRestore(ctx context.Context, pool *pgxpool.Pool, now time.Time) error {
	queries := sqlc.New(pool)
	// Asked first: the INSERT alone would find another install's table further
	// down the search path.
	tables, err := queries.GetDatabaseTables(ctx, goose.DefaultTablename)
	if err != nil {
		return err
	}
	if !tables.HasRecordedRestore {
		return fmt.Errorf("the database %q holds nothing a release of amplop saved: restore a backup of amplop into it first", tables.Name)
	}
	return queries.RecordRestore(ctx, now)
}

// Generation returns the generation of the database of pool: a random value
// that [Migrate] replaces when it prepares the database after a recorded
// restore.
func Generation(ctx context.Context, pool *pgxpool.Pool) (uuid.UUID, error) {
	return sqlc.New(pool).GetDatabaseGeneration(ctx)
}

// prepareRestored prepares the database of pool for use after a recorded
// restore, in one transaction, and logs that to logger: it empties the
// tables of the schema transient, records an audit event, gives the database
// a new generation, and deletes the record. An error leaves the database as it
// was, with the record for the next [Migrate], unless only the commit's answer
// was lost: then the work is done, and the next one finds no record.
//
// DESIGN: an older release that may run on the database prepares it as that
// release knows how, then serves. The new generation shows this to a later
// one. A release that adds a step here saves the generation it did the step
// for, in a column of the step's own and in the step's transaction. Its
// migration fills the column with the generation the database has, so an
// upgrade alone owes nothing. While the two differ the step is owed, and
// [checkUse] must refuse the database. Such a step runs late, beside copies
// of the older release and on what they saved since the restore. A step that
// cannot is sure only from the release after the one that adds it: there
// [previousRelease] has the step too, and any release without it is kept out.
func prepareRestored(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error {
	err := pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// 1. Delete the record, which locks its row: a [RecordRestore] that comes
		// now waits, then records anew, and the next update prepares the database
		// again. Deleted later, that new record would go with this one.
		restoredAt, err := queries.DeleteRecordedRestore(ctx)
		if err != nil {
			return err
		}

		// 2. Prepare the database, in any order.
		if err := emptyTransient(ctx, tx); err != nil {
			return err
		}
		if err := InsertAuditEvent(ctx, tx, restoredAt, databaseRestoredAction, nil, nil); err != nil {
			return err
		}
		return queries.RenewDatabaseGeneration(ctx, &restoredAt)
	})
	if err != nil {
		return fmt.Errorf("prepare the restored database: %w", err)
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "prepared the restored database: everyone has to sign in again, and links emailed before the restore no longer work")
	return nil
}

// emptyTransient deletes every row of the schema transient in tx. A backup
// leaves them out, but a disk snapshot or a host's own restore brings them
// back, e.g. a session that was ended since.
func emptyTransient(ctx context.Context, tx pgx.Tx) error {
	// The tables come from the catalog, so one a later migration adds is
	// emptied too. DELETE and not TRUNCATE, which would wait for a pg_dump
	// that runs. The order does not matter: a foreign key between two of them
	// cascades, which TestTransientTables holds.
	rows, err := tx.Query(ctx, `SELECT format('DELETE FROM %I.%I', schemaname, tablename) FROM pg_tables WHERE schemaname = 'transient'`)
	if err != nil {
		return err
	}
	statements, err := pgx.CollectRows(rows, pgx.RowTo[string])
	if err != nil {
		return err
	}
	for _, statement := range statements {
		if _, err := tx.Exec(ctx, statement); err != nil {
			return err
		}
	}
	return nil
}
