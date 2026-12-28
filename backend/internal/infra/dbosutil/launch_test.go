package dbosutil

import (
	"context"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// A worker whose opening waits for the database gives up once its caller's
// context ends, wherever it waits.
func TestWorkerOpeningCancelled(t *testing.T) {
	for name, table := range map[string]string{
		"while the pool checks the database":  "goose_db_version",
		"while DBOS checks its tables":        "dbos.dbos_migrations",
		"while the first schedules are saved": "dbos.workflow_schedules",
	} {
		t.Run(name, func(t *testing.T) {
			// Given a worker opening on a table another session holds.
			url := postgrestest.Migrated(t)
			holder, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, holder.Close(context.Background())) })
			_, err = holder.Exec(t.Context(), "BEGIN; LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			opened := make(chan error, 1)
			go func() {
				_, err := NewWorker(ctx, databaseSettings(url), "amplop test", "worker", DefaultSettings(), discard)
				opened <- err
			}()
			postgrestest.WaitForLockBy(t, holder, "amplop test", "the worker's opening did not wait")

			// When its caller's context ends.
			cancel()

			// Then the opening ends with an error, though the table is still held.
			err = postgrestest.Receive(t, opened, "the opening went on")
			assert.ErrorContains(t, err, context.Canceled.Error())
		})
	}
}

// A client whose opening waits for the database as DBOS checks its tables
// gives up once its caller's context ends.
func TestClientOpeningCancelled(t *testing.T) {
	// Given a client opening on a table another session holds.
	url := postgrestest.Migrated(t)
	holder, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, holder.Close(context.Background())) })
	_, err = holder.Exec(t.Context(), "BEGIN; LOCK TABLE dbos.dbos_migrations IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	opened := make(chan error, 1)
	go func() {
		_, err := NewClient(ctx, databaseSettings(url), "amplop test", discard)
		opened <- err
	}()
	postgrestest.WaitForLockBy(t, holder, "amplop test", "the client's opening did not wait")

	// When its caller's context ends.
	cancel()

	// Then the opening ends with an error, though the table is still held.
	err = postgrestest.Receive(t, opened, "the opening went on")
	assert.ErrorContains(t, err, context.Canceled.Error())
}

// A client that opened in time still works once its caller's context has
// ended, so a copy that is stopping can save jobs until its requests end.
func TestClientLivesOn(t *testing.T) {
	// Given
	ctx, cancel := context.WithCancel(t.Context())
	client, err := NewClient(ctx, databaseSettings(postgrestest.Migrated(t)), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })

	// When
	cancel()

	// Then
	_, err = dbos.ListWorkflows(client.DBOS())
	assert.NoError(t, err)
}

// A client that opened just as its caller's context ended is not returned:
// DBOS is shut down, and no session is left.
func TestClientOpenedTooLate(t *testing.T) {
	// Given a caller's context that ends once DBOS has read the database.
	url := postgrestest.Migrated(t)
	ctx, cancel := context.WithCancel(t.Context())
	var shutDown atomic.Bool
	logger := slog.New(lineWatch{slog.DiscardHandler, func(message string) {
		switch message {
		case "System database initialized":
			cancel()
		case "Shutting down DBOS context":
			shutDown.Store(true)
		}
	}})

	// When
	_, err := NewClient(ctx, databaseSettings(url), "amplop test", logger)

	// Then
	require.ErrorIs(t, err, context.Canceled)
	assert.True(t, shutDown.Load(), "DBOS was not shut down")
	requireNoSessions(t, url, "amplop test")
}

// A client that opened just as its caller's context ended, and that DBOS could
// not shut down in time, says both. The test waits stageTimeout out: DBOS's
// shutdown counts by the real clock.
func TestClientOpenedTooLateUnfinished(t *testing.T) {
	t.Parallel()
	// Given a caller's context that ends once DBOS has read the database, and
	// a loop of DBOS that ends only once its shutdown waits for it no longer. A
	// client's loop polls, though DBOS calls it a listener where it gives up.
	url := postgrestest.Migrated(t)
	ctx, cancel := context.WithCancel(t.Context())
	gaveUp := make(chan struct{})
	logger := slog.New(lineWatch{slog.DiscardHandler, func(message string) {
		switch message {
		case "System database initialized":
			cancel()
		case "Notification poller loop exiting":
			<-gaveUp
		case "Notification listener loop did not finish in time":
			close(gaveUp)
		}
	}})

	// When
	_, err := NewClient(ctx, databaseSettings(url), "amplop test", logger)

	// Then
	require.ErrorIs(t, err, context.Canceled)
	assert.ErrorContains(t, err, "waiting for: system database notification listener")
}

// A worker that opened just as its caller's context ended, and that DBOS did
// not shut down in time, says both. The test waits shutdownBudget out, by the
// real clock as in [TestClientOpenedTooLateUnfinished].
func TestWorkerOpenedTooLateUnfinished(t *testing.T) {
	t.Parallel()
	// Given a caller's context that ends once DBOS has read the database, and
	// a shutdown of DBOS that does not get past its first line.
	url := postgrestest.Migrated(t)
	ctx, cancel := context.WithCancel(t.Context())
	testEnds := make(chan struct{})
	t.Cleanup(func() { close(testEnds) })
	logger := slog.New(lineWatch{slog.DiscardHandler, func(message string) {
		switch message {
		case "System database initialized":
			cancel()
		case "Shutting down DBOS context":
			<-testEnds
		}
	}})

	// When
	_, err := NewWorker(ctx, databaseSettings(url), "amplop test", "worker", DefaultSettings(), logger)

	// Then
	require.ErrorContains(t, err, context.Canceled.Error())
	assert.ErrorIs(t, err, ErrShutdownUnfinished)
}

// An opening whose caller's context ended just as it finished counts as cut
// off, since what it opened could no longer run anything.
func TestOpenTiedEnded(t *testing.T) {
	// Given an opening that meets no error, though ctx ends at its last step.
	ctx, cancel := context.WithCancel(t.Context())
	open := func(context.Context) error {
		cancel()
		return nil
	}

	// When
	err := openTied(ctx, open)

	// Then
	require.ErrorIs(t, err, context.Canceled)
}

// What an opening opened lives on when its caller's context ends later, so
// that DBOS never saves a running workflow as cancelled.
func TestOpenTiedLivesOn(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given an opening that ended in time.
		ctx, cancel := context.WithCancel(t.Context())
		var opened context.Context
		require.NoError(t, openTied(ctx, func(opening context.Context) error {
			opened = opening
			return nil
		}))

		// When the caller's context ends, and all that follows from it is done.
		cancel()
		synctest.Wait()

		// Then
		assert.NoError(t, opened.Err())
	})
}

// [Worker.Shutdown] ends a launch that waits for a database that is away, and
// says that no work was left running. DBOS documents that a launch tries again
// "until the context is cancelled or shut down" (docs.dbos.dev, Go
// configuration reference, "System database startup").
func TestWorkerShutdownDatabaseAway(t *testing.T) {
	// Given a launch that has met a database that takes no connections.
	url := postgrestest.Migrated(t)
	retried := make(chan struct{})
	tellRetried := sync.OnceFunc(func() { close(retried) })
	logger := slog.New(lineWatch{slog.DiscardHandler, func(message string) {
		if strings.HasPrefix(message, "Retrying database connection") {
			tellRetried()
		}
	}})
	worker, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", DefaultSettings(), logger)
	require.NoError(t, err)
	refuseConnections(t, url)
	launched := make(chan error, 1)
	go func() { launched <- worker.Launch() }()
	postgrestest.Receive(t, retried, "the launch did not try again")

	// When the worker shuts down.
	err = worker.Shutdown()

	// Then nothing was left running, and the launch ended.
	require.NoError(t, err)
	assert.Error(t, postgrestest.Receive(t, launched, "the launch went on"))
}

// A launch that fails as it recovers the runs its name left pending has begun
// no run, neither those nor a queued one. DBOS does not document that it
// recovers before it takes runs, and a copy asked to stop in that moment lets
// its name go because of it (launchUntil in package server).
func TestWorkerLaunchFailedEarly(t *testing.T) {
	// Given a run a worker left pending, and one that waits in a queue.
	url := postgrestest.Migrated(t)
	firstStepRuns.Store(0)
	secondStarted, secondStopped, secondGate = make(chan struct{}, 2), make(chan struct{}, 2), make(chan struct{})
	// DBOS logs the line as it begins to take runs. The runs alone would not
	// show that it did so before a launch failed: the launch ends too soon.
	const line = "Queue runner started"
	var takesRuns atomic.Bool
	logger := slog.New(lineWatch{slog.DiscardHandler, func(message string) {
		if message == line {
			takesRuns.Store(true)
		}
	}})
	open := func() *Worker {
		settings := DefaultSettings()
		settings.QueuePoll = 10 * time.Millisecond
		worker, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", settings, logger)
		require.NoError(t, err)
		require.NoError(t, worker.AddQueue(testQueues[0], dbos.QueueConflictNeverUpdate))
		require.NoError(t, worker.Listen(testQueues[0]))
		dbos.RegisterWorkflow(worker.ctx, twoSteps, dbos.WithWorkflowName("two-steps"))
		return worker
	}
	first := open()
	require.NoError(t, first.Launch())
	require.True(t, takesRuns.Swap(false), "DBOS no longer logs %q", line)
	_, err := dbos.RunWorkflow(first.ctx, twoSteps, "", dbos.WithWorkflowID("pending"))
	require.NoError(t, err)
	postgrestest.Receive(t, secondStarted, "the run did not start")
	require.NoError(t, first.Shutdown())
	second := open()
	_, err = dbos.Enqueue[string](second.ctx, testQueues[0], "two-steps", "", dbos.WithEnqueueWorkflowID("queued"), dbos.WithEnqueueApplicationVersion(applicationVersion))
	require.NoError(t, err)

	// And a database that refuses to recover the first, but not to start the
	// second.
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'recovery refused'; END $$;
		CREATE TRIGGER refuse BEFORE UPDATE ON dbos.workflow_status FOR EACH ROW WHEN (OLD.workflow_uuid = 'pending') EXECUTE FUNCTION refuse()`)
	require.NoError(t, err)

	// When
	err = second.Launch()

	// Then
	require.ErrorContains(t, err, "recovery refused")
	require.NoError(t, second.Shutdown())
	assert.False(t, takesRuns.Load(), "DBOS took runs before it had recovered")
	assert.Equal(t, int32(1), firstStepRuns.Load(), "the queued run began")
	assert.Empty(t, secondStarted, "a run went on")
	assert.Equal(t, "PENDING", workflowStatus(t, url, "pending"))
	assert.Equal(t, "ENQUEUED", workflowStatus(t, url, "queued"))
}

// lineWatch calls on with the message of each line DBOS logs, from the
// goroutine that logs it.
type lineWatch struct {
	slog.Handler
	on func(message string)
}

func (h lineWatch) Enabled(context.Context, slog.Level) bool { return true }

// WithAttrs keeps the watch: DBOS's database part logs with an attribute.
func (h lineWatch) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h lineWatch) Handle(_ context.Context, r slog.Record) error {
	h.on(r.Message)
	return nil
}

// refuseConnections makes the database at url end its sessions and take no
// new ones.
func refuseConnections(t *testing.T, url string) {
	t.Helper()
	cfg, err := pgx.ParseConfig(url)
	require.NoError(t, err)
	name := cfg.Database
	cfg.Database = "postgres"
	admin, err := pgx.ConnectConfig(t.Context(), cfg)
	require.NoError(t, err)
	defer admin.Close(t.Context())
	_, err = admin.Exec(t.Context(), "ALTER DATABASE "+pgx.Identifier{name}.Sanitize()+" ALLOW_CONNECTIONS false")
	require.NoError(t, err)
	_, err = admin.Exec(t.Context(), "SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1", name)
	require.NoError(t, err)
}
