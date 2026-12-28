package dbosutil

import (
	"context"
	"log/slog"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// A worker needs the workflow tables amplop migrate creates; it never
// creates them itself. Without them its error names what failed and the
// tables' version, and neither the error nor the worker's log, at Debug,
// holds the database password. No session is left, as in
// [TestClientNoWorkflowTables].
func TestWorkerNoWorkflowTables(t *testing.T) {
	// Given
	url := withoutWorkflowTables(t)
	logs := gatedio.NewByteBuffer()
	logger := slog.New(slog.NewTextHandler(logs, &slog.HandlerOptions{Level: slog.LevelDebug}))

	// When
	_, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", DefaultSettings(), logger)

	// Then
	require.ErrorContains(t, err, "open DBOS: ")
	require.ErrorContains(t, err, "is at schema version 0")
	assert.NotContains(t, err.Error(), postgrestest.Password())
	assert.NotContains(t, logs.String(), postgrestest.Password())
	requireNoSessions(t, url, "amplop test")
}

// DBOS's own variables would replace the version and ID that decide which
// work a worker resumes, so a worker refuses to start with either set.
func TestWorkerDBOSOverrides(t *testing.T) {
	for _, name := range []string{"DBOS__APPVERSION", "DBOS__VMID"} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(name, "other")

			_, err := NewWorker(t.Context(), postgres.Settings{URL: "postgres://u@127.0.0.1:1/amplop"}, "amplop test", "worker", DefaultSettings(), discard)

			require.ErrorContains(t, err, name)
		})
	}
}

// A worker launches on a migrated database, on a pool of workerPoolSize
// connections, and shuts down, closing the pool.
func TestWorkerLaunch(t *testing.T) {
	worker, err := NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	assert.Equal(t, int32(workerPoolSize), worker.pool.Stat().MaxConns())

	require.NoError(t, worker.Launch())

	require.NoError(t, worker.Shutdown())
	assert.Error(t, worker.pool.Ping(t.Context()), "the worker's pool still answers after Shutdown")
}

// A failed launch reports [ErrShutdownUnfinished]: DBOS's error does not
// say whether its teardown of the launch finished, so the caller must not
// wait for work it may have left running. Launch on a derived context fails, as
// DBOS documents.
func TestWorkerLaunchFailed(t *testing.T) {
	worker, err := NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	root := worker.ctx
	t.Cleanup(func() { assert.NoError(t, dbos.Shutdown(root, stageTimeout)) })
	worker.ctx = dbos.WithValue(root, launchFailedKey{}, true)

	err = worker.Launch()

	assert.ErrorIs(t, err, ErrShutdownUnfinished)
}

// launchFailedKey is the key of the value that derives a context in
// [TestWorkerLaunchFailed].
type launchFailedKey struct{}

// Nothing is added to a worker once it has launched: the cleanup
// workflow's runs read its cleanups from DBOS's goroutines.
func TestWorkerLaunched(t *testing.T) {
	// Given a launched worker.
	worker, err := NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	batch := func(context.Context) (int, bool, error) { return 0, false, nil }
	spec := dbos.ScheduleSpec{ScheduleName: "amplop.test-schedule", Schedule: "0 * * * * *", WorkflowName: cleanupWorkflow}

	// When each add method is called.
	errs := map[string]error{
		"AddQueue":    worker.AddQueue("amplop.test-a", dbos.QueueConflictNeverUpdate),
		"Listen":      worker.Listen("amplop.test-a"),
		"AddSchedule": worker.AddSchedule(spec),
		"AddCleanup":  worker.AddCleanup("test-rows", batch, Hourly),
	}

	// Then each refuses.
	for name, err := range errs {
		assert.ErrorIs(t, err, errLaunched, name)
	}
}

// wait bounds every wait for a workflow in these tests.
const wait = 10 * time.Second

// Counters and gates for [twoSteps]. Each test that uses them resets them.
var (
	firstStepRuns atomic.Int32
	secondStarted chan struct{}
	secondStopped chan struct{}
	secondGate    chan struct{}
)

// twoSteps runs a first step, then a second that waits for [secondGate] or
// for the workflow to be cancelled, e.g. by [Worker.Shutdown].
func twoSteps(ctx dbos.Context, input string) (string, error) {
	_, err := dbos.RunAsStep(ctx, func(context.Context) (int32, error) {
		return firstStepRuns.Add(1), nil
	}, dbos.WithStepName("first"))
	if err != nil {
		return "", err
	}

	return dbos.RunAsStep(ctx, func(stepCtx context.Context) (string, error) {
		secondStarted <- struct{}{}
		select {
		case <-secondGate:
			return input + " done", nil
		case <-stepCtx.Done():
			secondStopped <- struct{}{}
			return "", stepCtx.Err()
		}
	}, dbos.WithStepName("second"))
}

// A worker that stops during a workflow leaves it pending, not cancelled;
// the next worker with the same ID resumes it at the step that did not
// finish.
func TestWorkerResume(t *testing.T) {
	// Given a worker stopped while a workflow waits in its second step.
	url := postgrestest.Migrated(t)
	firstStepRuns.Store(0)
	secondStarted = make(chan struct{}, 2)
	secondStopped = make(chan struct{}, 2)
	secondGate = make(chan struct{})

	first, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	dbos.RegisterWorkflow(first.ctx, twoSteps)
	require.NoError(t, first.Launch())
	_, err = dbos.RunWorkflow(first.ctx, twoSteps, "resume", dbos.WithWorkflowID("resume-1"))
	require.NoError(t, err)
	postgrestest.Receive(t, secondStarted, "second step started")

	require.NoError(t, first.Shutdown())
	postgrestest.Receive(t, secondStopped, "first worker's second step stopped")
	assert.Equal(t, "PENDING", workflowStatus(t, url, "resume-1"))

	// When another worker with the same ID launches, its second step free
	// to finish.
	close(secondGate)
	second, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	dbos.RegisterWorkflow(second.ctx, twoSteps)
	require.NoError(t, second.Launch())
	t.Cleanup(func() { assert.NoError(t, second.Shutdown()) })

	// Then the workflow finishes without running its first step again.
	handle, err := dbos.RetrieveWorkflow[string](second.ctx, "resume-1")
	require.NoError(t, err)
	result, err := handle.GetResult(dbos.WithHandleTimeout(wait))
	require.NoError(t, err)
	assert.Equal(t, "resume done", result)
	assert.Equal(t, int32(1), firstStepRuns.Load())
}

// stuckGate holds [stuck]'s step until the test ends.
var stuckGate chan struct{}

// stuck runs one step that ignores cancellation until [stuckGate] closes.
func stuck(ctx dbos.Context, _ string) (string, error) {
	return dbos.RunAsStep(ctx, func(context.Context) (string, error) {
		secondStarted <- struct{}{}
		<-stuckGate
		return "", nil
	}, dbos.WithStepName("stuck"))
}

// [Worker.Shutdown] gives up on a step that ignores cancellation: DBOS
// stops waiting for it once its stage time is over, and the error says
// work was left running, to every caller. The process then exits before its
// container is killed.
func TestWorkerShutdownStuckStep(t *testing.T) {
	// Given a worker running a step that ignores cancellation.
	secondStarted = make(chan struct{}, 1)
	stuckGate = make(chan struct{})
	t.Cleanup(func() { close(stuckGate) })

	worker, err := NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	dbos.RegisterWorkflow(worker.ctx, stuck)
	require.NoError(t, worker.Launch())
	_, err = dbos.RunWorkflow(worker.ctx, stuck, "")
	require.NoError(t, err)
	postgrestest.Receive(t, secondStarted, "stuck step started")

	// When two callers shut it down at once.
	start := microtime.Now()
	other := make(chan error, 1)
	go func() { other <- worker.Shutdown() }()
	err = worker.Shutdown()
	otherErr := postgrestest.Receive(t, other, "the other Shutdown did not return")

	// Then Shutdown returns in time, saying it left work running, and
	// leaves the pool open for that work.
	assert.Less(t, time.Since(start), shutdownBudget+time.Second)
	require.ErrorIs(t, err, ErrShutdownUnfinished)
	require.ErrorIs(t, otherErr, ErrShutdownUnfinished)
	assert.NoError(t, worker.pool.Ping(t.Context()), "Shutdown closed the pool under work it left running")
}

// workflowStatus returns the status DBOS recorded for workflow id at url,
// e.g. PENDING.
func workflowStatus(t *testing.T, url, id string) string {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	var status string
	err = conn.QueryRow(t.Context(), "SELECT status FROM dbos.workflow_status WHERE workflow_uuid = $1", id).Scan(&status)
	require.NoError(t, err)
	return status
}

// A schedule paused before a worker starts stays paused through the start,
// so a paused schedule never fires on its own: a worker saves its
// schedules again at every start.
func TestWorkerKeepsPausedSchedules(t *testing.T) {
	// Given every schedule saved by one start and then paused: the kit's
	// own and one of the test's.
	url := postgrestest.Migrated(t)
	spec := dbos.ScheduleSpec{ScheduleName: "amplop.test-schedule", Schedule: "0 * * * * *", CronTimezone: "UTC", WorkflowName: cleanupWorkflow}
	first, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	require.NoError(t, first.AddSchedule(spec))
	saved, err := dbos.ListSchedules(first.ctx)
	require.NoError(t, err)
	require.Len(t, saved, 3)
	var names []string
	for _, schedule := range saved {
		names = append(names, schedule.ScheduleName)
		require.NoError(t, dbos.PauseSchedule(first.ctx, schedule.ScheduleName))
	}
	require.NoError(t, first.Shutdown())

	// When a worker starts again.
	second, err := NewWorker(t.Context(), databaseSettings(url), "amplop test", "worker", DefaultSettings(), discard)
	require.NoError(t, err)
	require.NoError(t, second.AddSchedule(spec))
	require.NoError(t, second.Launch())
	t.Cleanup(func() { assert.NoError(t, second.Shutdown()) })

	// Then every schedule is still paused.
	for _, name := range names {
		schedule, err := dbos.GetSchedule(second.ctx, name)
		require.NoError(t, err)
		assert.Equal(t, dbos.ScheduleStatusPaused, schedule.Status, name)
	}
}
