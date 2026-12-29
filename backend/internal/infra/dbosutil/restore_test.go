package dbosutil

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

// The workflows of the runs a restore brings back in these tests, and their
// queue. An area's steps cancel the two dropped ones'.
const (
	keptWorkflow        = "amplop.test-kept"
	droppedWorkflow     = "amplop.test-dropped"
	alsoDroppedWorkflow = "amplop.test-dropped-too"
	restoredQueue       = "amplop.test-restored"
)

// recordedAt is when these tests record a restore.
var recordedAt = time.Date(2026, time.June, 1, 8, 30, 0, 0, time.UTC)

// saveRun saves a run of workflow with id through client, on the queue of these
// tests.
func saveRun(t *testing.T, client dbos.Client, workflow, id string, options ...dbos.EnqueueOption) {
	t.Helper()
	options = append(options, dbos.WithEnqueueWorkflowID(id), dbos.WithEnqueueApplicationVersion(applicationVersion))
	_, err := dbos.Enqueue[string](client, restoredQueue, workflow, "", options...)
	require.NoError(t, err)
}

// deduplicated gives a run a deduplication ID, as an account's sync has one.
func deduplicated(id string) dbos.EnqueueOption {
	return dbos.WithEnqueueDeduplicationID(id) //nolint:forbidigo // These tests show what a restore does to such a run.
}

// unfinishedRuns returns the URL of a database with runs in each state a run
// can wait in: those with an ID that starts with "pending" were taken by a
// worker named gone, which stopped. No worker runs on it any more.
func unfinishedRuns(t *testing.T) string {
	t.Helper()
	url := postgrestest.Migrated(t)

	// 1. Let a worker take three runs, and stop it.
	settings := DefaultSettings()
	settings.QueuePoll = 10 * time.Millisecond
	gone, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "gone", settings, discard)
	require.NoError(t, err)
	started := make(chan struct{}, 3)
	kept := func(ctx dbos.Context, _ string) (string, error) {
		started <- struct{}{}
		<-ctx.Done()
		return "", ctx.Err()
	}
	dropped := func(ctx dbos.Context, input string) (string, error) { return kept(ctx, input) }
	dbos.RegisterWorkflow(gone.ctx, kept, dbos.WithWorkflowName(keptWorkflow))
	dbos.RegisterWorkflow(gone.ctx, dropped, dbos.WithWorkflowName(droppedWorkflow))
	require.NoError(t, gone.AddQueue(restoredQueue, dbos.QueueConflictNeverUpdate))
	require.NoError(t, gone.Listen(restoredQueue))
	require.NoError(t, gone.Launch())
	saveRun(t, gone.ctx, keptWorkflow, "pending")
	saveRun(t, gone.ctx, keptWorkflow, "pending deduplicated", deduplicated("one"))
	saveRun(t, gone.ctx, droppedWorkflow, "pending dropped")
	for range cap(started) {
		postgrestest.Receive(t, started, "the worker did not take the runs")
	}
	require.NoError(t, gone.Shutdown())

	// 2. Save the runs no worker took.
	client, err := NewClient(t.Context(), databaseSettings(url), "amplop test client", discard)
	require.NoError(t, err)
	defer func() { require.NoError(t, client.Close()) }()
	saveRun(t, client.DBOS(), keptWorkflow, "queued")
	saveRun(t, client.DBOS(), keptWorkflow, "queued deduplicated", deduplicated("two"))
	saveRun(t, client.DBOS(), droppedWorkflow, "queued dropped")
	saveRun(t, client.DBOS(), alsoDroppedWorkflow, "delayed dropped", dbos.WithEnqueueDelay(time.Hour))
	return url
}

// savedRun is what a test reads of one run.
type savedRun struct{ Status, Deduplication string }

// readRuns returns every run of the database db reads, by ID.
func readRuns(t *testing.T, db *pgxpool.Pool) map[string]savedRun {
	t.Helper()
	rows, err := db.Query(t.Context(), `SELECT workflow_uuid, status, coalesce(deduplication_id, '') FROM dbos.workflow_status`)
	require.NoError(t, err)
	runs := map[string]savedRun{}
	var id string
	var run savedRun
	_, err = pgx.ForEachRow(rows, []any{&id, &run.Status, &run.Deduplication}, func() error {
		runs[id] = run
		return nil
	})
	require.NoError(t, err)
	return runs
}

// openPool returns a pool on the database at url, closed when the test ends.
func openPool(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()
	db, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	return db
}

// recordRestore records a restore of the database at url at [recordedAt], as
// amplop record-restore does.
func recordRestore(t *testing.T, url string) {
	t.Helper()
	_, err := postgres.ConnectAndRecordRestore(t.Context(), databaseSettings(url), "amplop record-restore", recordedAt)
	require.NoError(t, err)
}

// dropTheirs are an area's steps that cancel the runs of [droppedWorkflow] and
// [alsoDroppedWorkflow].
func dropTheirs(_ context.Context, jobs *Client) error {
	return jobs.CancelUnfinished(droppedWorkflow, alsoDroppedWorkflow)
}

// settledRuns are the runs of [unfinishedRuns] after a restore with
// [dropTheirs].
func settledRuns(t *testing.T, before map[string]savedRun) map[string]savedRun {
	t.Helper()
	settled := map[string]savedRun{}
	for id, run := range before {
		switch id {
		case "pending":
			run.Status = "ENQUEUED"
		case "queued", "queued deduplicated":
		default:
			run.Status, run.Deduplication = "CANCELLED", ""
		}
		settled[id] = run
	}
	return settled
}

// After a restore, the runs an area names are cancelled, whatever state they
// wait in. Of the other pending ones, whose worker may never start again, one
// with a deduplication ID is cancelled, for its schedule to save again, and
// every other goes back on its queue. A run that no worker had taken stays as
// it is.
func TestRestoreSettlesRuns(t *testing.T) {
	// Given
	url := unfinishedRuns(t)
	recordRestore(t, url)
	db := openPool(t, url)
	before := readRuns(t, db)
	var pending []string
	steps := RestoreSteps(func(ctx context.Context, jobs *Client) error {
		// An area comes first: it still sees which runs a worker had taken.
		runs, err := dbos.ListWorkflows(jobs.DBOS(), dbos.WithFilterStatus(dbos.WorkflowStatusPending))
		for _, run := range runs {
			pending = append(pending, run.ID)
		}
		return errors.Join(err, dropTheirs(ctx, jobs))
	}, nil)

	// When
	err := postgres.Migrate(t.Context(), databaseSettings(url), []postgres.RestoreSteps{{}, steps}, discard)

	// Then
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{"pending", "pending deduplicated", "pending dropped"}, pending)
	assert.Equal(t, settledRuns(t, before), readRuns(t, db))
}

// The time of the restored data is when its newest run was saved, not when an
// area's steps save one of their own.
func TestRestoreDataAsOf(t *testing.T) {
	// Given a database whose newest run is a day younger than the others.
	url := unfinishedRuns(t)
	recordRestore(t, url)
	db := openPool(t, url)
	_, err := db.Exec(t.Context(), `UPDATE dbos.workflow_status SET created_at = created_at - 86400000 * CASE workflow_uuid WHEN 'queued' THEN 1 ELSE 2 END`)
	require.NoError(t, err)
	var newest time.Time
	require.NoError(t, db.QueryRow(t.Context(), `SELECT to_timestamp(created_at / 1000.0) FROM dbos.workflow_status WHERE workflow_uuid = 'queued'`).Scan(&newest))
	var given postgres.Restore
	steps := RestoreSteps(nil, func(ctx context.Context, tx pgx.Tx, jobs *Client, restore postgres.Restore) error {
		saveRun(t, jobs.DBOS(), keptWorkflow, "saved by a step", InTx(ctx, tx)...)
		given = restore
		return nil
	})

	// When
	err = postgres.Migrate(t.Context(), databaseSettings(url), []postgres.RestoreSteps{steps}, discard)

	// Then the database keeps it, and the area's step was handed the same.
	require.NoError(t, err)
	var saved postgres.Restore
	require.NoError(t, db.QueryRow(t.Context(), "SELECT generation, data_as_of FROM database_generation").Scan(&saved.Generation, &saved.DataAsOf))
	require.NotNil(t, saved.DataAsOf)
	assert.WithinDuration(t, newest, *saved.DataAsOf, 0)
	require.NotNil(t, given.DataAsOf)
	assert.WithinDuration(t, newest, *given.DataAsOf, 0)
	assert.Equal(t, time.UTC, given.DataAsOf.Location())
	assert.Equal(t, saved.Generation, given.Generation)
}

// refuse returns the SQL that makes a write to a table fail with "refused by the
// test" when the condition holds, e.g. "UPDATE ON users" and "NEW.id = 1".
func refuse(write, when string) string {
	return `CREATE SCHEMA trap; CREATE FUNCTION trap.refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused by the test'; END $$;
		CREATE TRIGGER refuse BEFORE ` + write + ` FOR EACH ROW WHEN (` + when + `) EXECUTE FUNCTION trap.refuse()`
}

// An update that is cut short while it prepares a restored database, wherever
// that is, says so and leaves the restore recorded. The next one then ends as
// one that nothing cut: the same runs, rows, and time of the data.
func TestRestoreCutShort(t *testing.T) {
	const (
		hide   = "ALTER TABLE dbos.workflow_status RENAME TO hidden"
		show   = "ALTER TABLE dbos.hidden RENAME TO workflow_status"
		remove = "DROP SCHEMA trap CASCADE"
	)
	refused := errors.New("refused by the test")

	// Given a backup with runs in every state.
	url := unfinishedRuns(t)
	db := openPool(t, url)
	restore := postgrestest.Backup(t, url)
	before := readRuns(t, db)
	var newest time.Time
	require.NoError(t, db.QueryRow(t.Context(), `SELECT to_timestamp(max(created_at) / 1000.0) FROM dbos.workflow_status`).Scan(&newest))

	for name, c := range map[string]struct {
		cut, mend string // run on the restored database before the update, and after it
		// runs and rows are what the area's steps do besides their work.
		runs func() error
		rows func() error
		want string
	}{
		"while it reads the newest run, no row changed": {cut: hide, mend: show, want: "read the newest job run: "},
		"in an area's runs, no row changed":             {runs: func() error { return refused }, want: "settle its job runs: refused by the test"},
		"while it lists the pending runs, no row changed": {
			runs: func() error { _, err := db.Exec(t.Context(), hide); return err }, mend: show,
			want: "settle the job runs left pending: ",
		},
		"while it cancels a pending run, no row changed": {
			cut: refuse("UPDATE ON dbos.workflow_status", "NEW.workflow_uuid = 'pending deduplicated'"), mend: remove,
			want: "settle the job runs left pending: ",
		},
		"while it resumes the others, no row changed": {
			cut: refuse("UPDATE ON dbos.workflow_status", "NEW.workflow_uuid = 'pending'"), mend: remove,
			want: "settle the job runs left pending: ",
		},
		"in an area's rows, no row changed": {rows: func() error { return refused }, want: "prepare the restored database: refused by the test"},
		"at the last write, no row changed": {cut: refuse("INSERT ON audit_events", "true"), mend: remove, want: "prepare the restored database: "},
	} {
		t.Run(name, func(t *testing.T) {
			// Given that backup restored, and what cuts the update short.
			restore(t)
			recordRestore(t, url)
			_, err := db.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now()); "+c.cut)
			require.NoError(t, err)
			migrate := func(runs, rows func() error) error {
				steps := RestoreSteps(
					func(ctx context.Context, jobs *Client) error {
						return errors.Join(dropTheirs(ctx, jobs), call(runs))
					},
					func(ctx context.Context, tx pgx.Tx, jobs *Client, _ postgres.Restore) error {
						_, err := tx.Exec(ctx, "UPDATE users SET email = 'changed-' || email")
						saveRun(t, jobs.DBOS(), keptWorkflow, "saved with the rows", InTx(ctx, tx)...)
						return errors.Join(err, call(rows))
					})
				return postgres.Migrate(t.Context(), databaseSettings(url), []postgres.RestoreSteps{steps}, discard)
			}

			// When
			cut := migrate(c.runs, c.rows)

			// Then the restore is still recorded, and no row changed.
			require.ErrorContains(t, cut, "prepare the restored database: ")
			require.ErrorContains(t, cut, c.want)
			_, err = db.Exec(t.Context(), c.mend)
			require.NoError(t, err)
			records, email := readPrepared(t, db)
			assert.Equal(t, 1, records)
			assert.Equal(t, "admin@example.com", email)
			assert.NotContains(t, readRuns(t, db), "saved with the rows")

			// And the next update ends the work.
			require.NoError(t, migrate(nil, nil))
			records, email = readPrepared(t, db)
			assert.Zero(t, records)
			assert.Equal(t, "changed-admin@example.com", email)
			want := settledRuns(t, before)
			want["saved with the rows"] = savedRun{Status: "ENQUEUED"}
			assert.Equal(t, want, readRuns(t, db))
			var asOf time.Time
			require.NoError(t, db.QueryRow(t.Context(), "SELECT data_as_of FROM database_generation").Scan(&asOf))
			assert.WithinDuration(t, newest, asOf, 0)
		})
	}
}

// call calls f, if there is one.
func call(f func() error) error {
	if f == nil {
		return nil
	}
	return f()
}

// readPrepared returns how many restores wait to be prepared for in db's
// database, and the email address of its only user.
func readPrepared(t *testing.T, db *pgxpool.Pool) (records int, email string) {
	t.Helper()
	require.NoError(t, db.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM recorded_restore), email FROM users").Scan(&records, &email))
	return records, email
}

// An area whose rows take long still saves its jobs: a save in the transaction
// works after the limit that ends every other call of the job library.
func TestRestoreSaveAfterLimit(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	recordRestore(t, url)
	synctest.Test(t, func(t *testing.T) {
		steps := RestoreSteps(nil, func(ctx context.Context, tx pgx.Tx, jobs *Client, _ postgres.Restore) error {
			<-jobs.client.Done()
			saveRun(t, jobs.DBOS(), keptWorkflow, "saved late", InTx(ctx, tx)...)
			return nil
		})

		// When
		err := postgres.Migrate(t.Context(), databaseSettings(url), []postgres.RestoreSteps{steps}, discard)

		// Then
		require.NoError(t, err)
	})
	assert.Equal(t, map[string]savedRun{"saved late": {Status: "ENQUEUED"}}, readRuns(t, openPool(t, url)))
}

// A step after a restore cannot open a transaction of its own, which would run
// on a connection that does not hold the update's lock.
func TestRestoreClientTxRefused(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	recordRestore(t, url)
	var refusals []error
	open := func(ctx context.Context, jobs *Client) {
		refusals = append(refusals, jobs.Tx(ctx, func(pgx.Tx) error { return nil }))
	}
	steps := RestoreSteps(
		func(ctx context.Context, jobs *Client) error { open(ctx, jobs); return nil },
		func(ctx context.Context, _ pgx.Tx, jobs *Client, _ postgres.Restore) error {
			open(ctx, jobs)
			return nil
		})

	// When
	err := postgres.Migrate(t.Context(), databaseSettings(url), []postgres.RestoreSteps{steps}, discard)

	// Then
	require.NoError(t, err)
	require.Len(t, refusals, 2)
	for _, refusal := range refusals {
		require.ErrorIs(t, refusal, errOnUpdate)
	}
}

// The cancel of an area's runs reports that the job library could not list
// them: a run nobody cancelled would go on.
func TestCancelUnfinishedFails(t *testing.T) {
	// Given a client whose workflow tables are gone.
	url := postgrestest.Migrated(t)
	client, err := NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	_, err = openPool(t, url).Exec(t.Context(), "ALTER TABLE dbos.workflow_status RENAME TO hidden")
	require.NoError(t, err)

	// When
	err = client.CancelUnfinished(droppedWorkflow)

	// Then
	require.ErrorContains(t, err, "workflow_status")
}
