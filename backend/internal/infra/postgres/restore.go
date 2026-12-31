package postgres

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/pressly/goose/v3"

	"amplop/internal/infra/postgres/sqlc"
)

// databaseRestoredAction is the audit event of a restore, which the check of
// audit_events names too.
const databaseRestoredAction = "database-restored"

// ConnectAndRecordRestore connects to the database settings name, its
// connection named appName as [Open] names a pool's, and records at now that
// it was restored, as [RecordRestore] does, for a restore amplop did not do
// itself. While a copy of amplop runs on the database it returns an error,
// with nothing recorded. It returns the database's name.
//
// DESIGN: it does not ask whether this release may update the database, as
// [OpenBeforeUpdate] does. Every release from the first on reads the record,
// and a release that may not run here still refuses to start and names the one
// that may. Refused here, an operator would start that release with nothing
// recorded.
func ConnectAndRecordRestore(ctx context.Context, settings Settings, appName string, now time.Time) (string, error) {
	cfg, err := poolConfig(settings, appName)
	if err != nil {
		return "", err
	}
	pool, err := connect(ctx, cfg, prepareConn)
	if err != nil {
		return "", err
	}
	defer pool.Close()
	if err := CheckCopiesStopped(ctx, pool); err != nil {
		return "", fmt.Errorf("nothing was saved: %w", err)
	}
	return cfg.ConnConfig.Database, RecordRestore(ctx, pool, now)
}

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

// LastRestore returns when the last restore that [Migrate] has handled was
// recorded, or nil when there was none, and the time its data is from, or nil
// when that is not known. It reads on db.
func LastRestore(ctx context.Context, db sqlc.DBTX) (restoredAt, dataAsOf *time.Time, err error) {
	row, err := sqlc.New(db).GetLastRestore(ctx)
	if err != nil {
		return nil, nil, err
	}
	return row.RestoredAt, row.DataAsOf, nil
}

// prepareRestored prepares the database of pool for use after a recorded
// restore, and logs that to logger. It cancels the job runs each area's
// steps name, then settles every other pending one ([settlePending]). Then,
// in one transaction, it deletes the record, empties the tables of the
// schema transient, gives the database a new generation, runs each area's
// rows, and records an audit event. An error leaves the record for the next
// [Migrate], which does all of it again, unless only the commit's answer was
// lost: then the work is done, and the next one finds no record.
//
// NOTE: DBOS lists, cancels, resumes, and saves job runs on one connection at
// a time (v1.11.0, from a run, not documented), so pool's one session is
// enough. If it needed a second, the call would wait for it until ctx ends.
func prepareRestored(ctx context.Context, pool *pgxpool.Pool, steps []RestoreSteps, logger *slog.Logger) error {
	// 1. Open the job library on the update's one session, for every step.
	jobs, err := newWorkflowContext(ctx, pool, workflowTablesVerify, logger)
	if err != nil {
		return fmt.Errorf("prepare the restored database: open the job library: %w", err)
	}
	defer dbos.Shutdown(jobs, dbosShutdownTimeout) //nolint:errcheck // It never launched, so nothing runs that could fail to stop.

	// 2. Read the time of the data before step 5 saves jobs of its own.
	dataAsOf, err := newestRun(jobs)
	if err != nil {
		return fmt.Errorf("prepare the restored database: read the newest job run: %w", err)
	}

	// 3. Let each area cancel runs before step 4, which settles only what the
	// areas leave ([RestoreSteps]). Neither can join step 5's transaction, and
	// both change nothing when they run twice.
	for _, step := range steps {
		if step.Runs == nil {
			continue
		}
		if err := step.Runs(ctx, jobs); err != nil {
			return fmt.Errorf("prepare the restored database: settle its job runs: %w", err)
		}
	}

	// 4. Settle the rest: the copy that ran them may never start again.
	if err := settlePending(jobs); err != nil {
		return fmt.Errorf("prepare the restored database: settle the job runs left pending: %w", err)
	}

	// 5. Change the rows and delete the record together.
	err = pgx.BeginTxFunc(ctx, pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		queries := sqlc.New(tx)

		// Delete the record first, which locks its row: a [RecordRestore] that
		// comes now waits, then records anew, and the next update prepares the
		// database again. Deleted later, that new record would go with this one.
		restoredAt, err := queries.DeleteRecordedRestore(ctx)
		if err != nil {
			return err
		}

		if err := emptyTransient(ctx, tx); err != nil {
			return err
		}
		generation, err := queries.RenewDatabaseGeneration(ctx, sqlc.RenewDatabaseGenerationParams{RestoredAt: &restoredAt, DataAsOf: dataAsOf})
		if err != nil {
			return err
		}
		for _, step := range steps {
			if step.Rows == nil {
				continue
			}
			if err := runRows(ctx, tx, jobs, step, Restore{Generation: generation, RestoredAt: restoredAt, DataAsOf: dataAsOf}); err != nil {
				return err
			}
		}
		return InsertAuditEvent(ctx, tx, restoredAt, databaseRestoredAction, nil, nil)
	})
	if err != nil {
		return fmt.Errorf("prepare the restored database: %w", err)
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "prepared the restored database: everyone has to sign in again, and links emailed before the restore no longer work")
	return nil
}

// RestoreSteps is what one area does to a restored database before amplop
// uses it, on the update's one session: a step writes only through what it is
// handed, and opens no connection. The job library it is handed closes before
// [Migrate] returns. dbosutil.RestoreSteps makes one from an area's functions.
// A nil step does nothing.
//
// DESIGN: an older release that may run on the database prepares it as that
// release knows how, then serves. The new generation shows this to a later
// one. A release that adds a step, here or in the kit, saves the generation it
// did the step for, in a column of the step's own and in the step's
// transaction. Its migration fills the column with the generation the database
// has, so an upgrade alone owes nothing. While the two differ the step is owed,
// and the kit must refuse the database: such a step changes checkUse too. It
// runs late, beside copies of the older release and on what they saved since
// the restore. A step that cannot is sure only from the release after the one
// that adds it: there previousRelease has the step too, and any release without
// it is kept out.
type RestoreSteps struct {
	// Runs cancels the job runs that must not go on after a restore.
	// settlePending says what becomes of the pending ones it leaves. It saves no
	// job, which Rows does in tx: one saved here would outlive an update that is
	// cut short, be saved again by the next, and pass for the newest run of the
	// data. It may run more than once.
	Runs func(ctx context.Context, jobs dbos.Context) error
	// Rows changes the area's rows and saves its new jobs in tx, the
	// transaction that also ends the restore. PostgreSQL ends the session
	// after a minute with no statement (idleTxTimeout), so it does nothing
	// slow between two. Any other call on jobs than a save in tx waits for
	// the session tx holds, and fails after rowsJobsLimit.
	Rows func(ctx context.Context, tx pgx.Tx, jobs dbos.Context, restore Restore) error
}

// rowsJobsLimit bounds the job library's calls while an area changes its rows.
// The transaction holds the update's one session, so a call that needs a
// session of its own waits: it ends here with an error, before PostgreSQL
// ends the idle session after a minute (idleTxTimeout).
const rowsJobsLimit = 30 * time.Second

// runRows runs step's rows with a handle on jobs that ends after
// rowsJobsLimit.
func runRows(ctx context.Context, tx pgx.Tx, jobs dbos.Context, step RestoreSteps, restore Restore) error {
	limited, cancel := dbos.WithTimeout(jobs, rowsJobsLimit)
	defer cancel()
	return step.Rows(ctx, tx, limited, restore)
}

// Restore is the restore an area's rows are prepared after.
type Restore struct {
	// Generation is the database's new generation. A step that a later release
	// adds saves it, which says for which restore the step was done
	// ([RestoreSteps]).
	Generation uuid.UUID
	// RestoredAt is when the restore was recorded.
	RestoredAt time.Time
	// DataAsOf is when, in UTC, the newest job run in the data was saved: at
	// the backup or before it, unless a copy ran on the restored data before the
	// restore was recorded. It is nil when the data holds no run.
	DataAsOf *time.Time
}

// newestRun returns when the newest job run was saved, or nil for none.
func newestRun(jobs dbos.Context) (*time.Time, error) {
	runs, err := dbos.ListWorkflows(jobs, dbos.WithFilterSortDesc(), dbos.WithFilterLimit(1),
		dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	if err != nil || len(runs) == 0 {
		return nil, err
	}
	at := runs[0].CreatedAt.UTC()
	return &at, nil
}

// settlePending cancels every pending run that has a deduplication ID, and
// puts every other one back on its queue, where any worker takes it and goes
// on from its first unfinished step.
//
// NOTE: DBOS forgets a resumed run's deduplication ID (v1.11.0, from its
// source, not documented), so a second run with that ID would start beside it.
// Whatever saved such a run saves it again: a lint rule asks for that at each
// use of such an ID.
func settlePending(jobs dbos.Context) error {
	runs, err := dbos.ListWorkflows(jobs, dbos.WithFilterStatus(dbos.WorkflowStatusPending),
		dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	if err != nil {
		return err
	}
	var cancelled, resumed []string
	for _, run := range runs {
		if run.DeduplicationID != "" {
			cancelled = append(cancelled, run.ID)
		} else {
			resumed = append(resumed, run.ID)
		}
	}
	if len(cancelled) > 0 {
		if err := dbos.CancelWorkflows(jobs, cancelled); err != nil {
			return err
		}
	}
	if len(resumed) == 0 {
		return nil
	}
	_, err = dbos.ResumeWorkflows[any](jobs, resumed)
	return err
}

// CheckCopiesStopped returns an error if a copy of amplop runs on the database
// of pool. A command that a running copy would undo or repeat calls it first.
//
// DESIGN: it asks who holds the copy lock ([HoldCopyLock]), and takes
// nothing. A copy that starts right after a command's look is no danger to a
// restore: either [Open] refuses it for the record, or it runs, and
// [Migrate], which looks again, prepares nothing until it stopped. A copy
// whose lock PostgreSQL just freed, e.g. since its session ended, is not
// seen either, and goes on until it notices (stopWhenLost in internal/server
// says how long its jobs can): so the guide has every copy stopped before
// the restore.
func CheckCopiesStopped(ctx context.Context, pool *pgxpool.Pool) error {
	// pg_locks shows the lock's 64-bit number in two columns
	// (https://www.postgresql.org/docs/18/view-pg-locks.html). In Go and not in
	// queries/, for the reason logWait's query gives.
	const held = `SELECT EXISTS (SELECT FROM pg_locks
		WHERE locktype = 'advisory' AND objsubid = 1
			AND database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND (classid::bigint << 32 | objid::bigint) = hashtextextended($1, 0))`
	var runs bool
	if err := pool.QueryRow(ctx, held, copyLock).Scan(&runs); err != nil {
		return err
	}
	if runs {
		return errors.New("another copy of amplop is still using this database. Stop amplop on every machine, then try again")
	}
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
