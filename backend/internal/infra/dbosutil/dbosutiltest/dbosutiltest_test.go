package dbosutiltest_test

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/dbosutil/dbosutiltest"
	"amplop/internal/infra/logging"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), nil, logger)
		},
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// wait bounds every wait for a run in these tests.
const wait = 10 * time.Second

// The names the tests' older runs are saved under, and the build under
// test registers.
const (
	queue    = "test.queue"
	workflow = "test.job"
)

// launch launches a worker of the job kit, the build under test, on
// database under name, running job as the workflow, and shuts it down when
// the test ends.
func launch(t *testing.T, database postgres.Settings, name string, job dbos.Workflow[map[string]int, string]) *dbosutil.Worker {
	t.Helper()
	settings := dbosutil.DefaultSettings()
	settings.PauseSchedules = true
	settings.QueuePoll = 10 * time.Millisecond
	worker, err := dbosutil.NewWorker(t.Context(), database, "amplop test", name, settings, logging.New(t.Output()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	dbos.RegisterWorkflow(worker.Context(), job, dbos.WithWorkflowName(workflow))
	require.NoError(t, worker.AddQueue(queue, dbos.QueueConflictNeverUpdate))
	require.NoError(t, worker.Listen(queue))
	require.NoError(t, worker.Launch())
	return worker
}

// jobsClient returns DBOS's client on database.
func jobsClient(t *testing.T, database postgres.Settings) dbos.Client {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), database, "amplop test", logging.New(t.Output()))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	return kit.DBOS()
}

// onlyRun returns the one run client's database holds.
func onlyRun(t *testing.T, client dbos.Client) dbos.WorkflowStatus {
	t.Helper()
	runs, err := dbos.ListWorkflows(client)
	require.NoError(t, err)
	require.Len(t, runs, 1)
	return runs[0]
}

// result waits for the run id on worker to end and returns its result.
func result(t *testing.T, worker *dbosutil.Worker, id string) string {
	t.Helper()
	handle, err := dbos.RetrieveWorkflow[string](worker.Context(), id)
	require.NoError(t, err)
	out, err := handle.GetResult(dbos.WithHandleTimeout(wait))
	require.NoError(t, err)
	return out
}

// input answers with the input's number.
func input(_ dbos.Context, in map[string]int) (string, error) {
	return fmt.Sprint(in["Number"]), nil
}

// A run left queued is taken by a worker registered under its names, which
// reads its input and ends it.
func TestLeaveOlderRunQueued(t *testing.T) {
	// Given a migrated database.
	database := databaseSettings(postgrestest.Migrated(t))

	// When a run is left with no steps.
	dbosutiltest.LeaveOlderRun(t, database, dbosutiltest.OlderRun{
		Queue: queue, Workflow: workflow, Input: map[string]any{"Number": 7},
	})

	// Then it waits under the older build's version, and this build's worker
	// ends it.
	client := jobsClient(t, database)
	run := onlyRun(t, client)
	require.Equal(t, dbos.WorkflowStatusEnqueued, run.Status)
	assert.Equal(t, "1", run.ApplicationVersion)
	worker := launch(t, database, "worker", input)
	assert.Equal(t, "7", result(t, worker, run.ID))
}

// A run left portable is taken and ended by a worker of this build, and DBOS
// lists it as a portable run.
func TestLeaveOlderRunPortable(t *testing.T) {
	// Given a migrated database.
	database := databaseSettings(postgrestest.Migrated(t))

	// When a portable run is left.
	dbosutiltest.LeaveOlderRun(t, database, dbosutiltest.OlderRun{
		Queue: queue, Workflow: workflow, Input: map[string]any{"Number": 7}, Portable: true,
	})

	// Then this build's worker ends it, and it is listed as portable.
	client := jobsClient(t, database)
	worker := launch(t, database, "worker", input)
	assert.Equal(t, "7", result(t, worker, onlyRun(t, client).ID))
	assert.Equal(t, dbos.PortableSerializerName, onlyRun(t, client).Serialization)
}

// A run with two steps and a wait is left pending with them recorded under
// their names, and a worker of the run's worker name ends it without
// running either step again.
func TestLeaveOlderRunTaken(t *testing.T) {
	// Given a migrated database.
	database := databaseSettings(postgrestest.Migrated(t))

	// When a run is left with two steps and a wait.
	dbosutiltest.LeaveOlderRun(t, database, dbosutiltest.OlderRun{
		Worker: "older-worker", Queue: queue, Workflow: workflow,
		Input:   map[string]any{"Number": 7},
		Steps:   []dbosutiltest.OlderStep{{Name: "first", Result: "one"}, {Name: "second", Result: []int{2, 3}}},
		Waiting: true,
	})

	// Then it is pending under its worker's name, with the three recorded.
	client := jobsClient(t, database)
	run := onlyRun(t, client)
	require.Equal(t, dbos.WorkflowStatusPending, run.Status)
	assert.Equal(t, "older-worker", run.ExecutorID)
	steps, err := dbos.GetWorkflowSteps(client, run.ID)
	require.NoError(t, err)
	names := make([]string, len(steps))
	for i, step := range steps {
		names[i] = step.StepName
	}
	assert.Equal(t, []string{"first", "second", "DBOS.sleep"}, names)

	// This build's worker of that name reads both results back.
	var ran atomic.Int32
	job := func(ctx dbos.Context, _ map[string]int) (string, error) {
		first, err := dbos.RunAsStep(ctx, func(context.Context) (string, error) {
			ran.Add(1)
			return "again", nil
		}, dbos.WithStepName("first"))
		if err != nil {
			return "", err
		}
		second, err := dbos.RunAsStep(ctx, func(context.Context) ([]int, error) {
			ran.Add(1)
			return nil, nil
		}, dbos.WithStepName("second"))
		if err != nil {
			return "", err
		}
		if _, err := dbos.Sleep(ctx, time.Millisecond); err != nil {
			return "", err
		}
		return fmt.Sprint(first, second), nil
	}
	worker := launch(t, database, "older-worker", job)

	assert.Equal(t, "one[2 3]", result(t, worker, run.ID))
	assert.Zero(t, ran.Load(), "a recorded step ran again")
}

// The stand-in takes from its run's queue alone: a run waiting on another
// queue goes on waiting.
func TestLeaveOlderRunOtherQueue(t *testing.T) {
	// Given a run waiting on a second queue, which DBOS has saved.
	database := databaseSettings(postgrestest.Migrated(t))
	client := jobsClient(t, database)
	const otherQueue, otherWorkflow = "test.other-queue", "test.other-job"
	_, err := dbos.RegisterQueue(client, otherQueue, dbos.WithQueueBasePollingInterval(10*time.Millisecond))
	require.NoError(t, err)
	dbosutiltest.LeaveOlderRun(t, database, dbosutiltest.OlderRun{Queue: otherQueue, Workflow: otherWorkflow, ID: "other", Input: map[string]any{}})

	// When a taken run is left on the first.
	dbosutiltest.LeaveOlderRun(t, database, dbosutiltest.OlderRun{
		Worker: "older-worker", Queue: queue, Workflow: workflow, Input: map[string]any{"Number": 7},
		Steps: []dbosutiltest.OlderStep{{Name: "first", Result: "one"}},
	})

	// Then the waiting run is still queued.
	waiting, err := dbos.ListWorkflows(client, dbos.WithFilterName(otherWorkflow))
	require.NoError(t, err)
	require.Len(t, waiting, 1)
	assert.Equal(t, dbos.WorkflowStatusEnqueued, waiting[0].Status)
}

// A run with an ID is saved under it.
func TestLeaveOlderRunID(t *testing.T) {
	// Given a migrated database.
	database := databaseSettings(postgrestest.Migrated(t))

	// When a run is left with an ID.
	dbosutiltest.LeaveOlderRun(t, database, dbosutiltest.OlderRun{
		Queue: queue, Workflow: workflow, ID: "older/7", Input: map[string]any{"Number": 7},
	})

	// Then the run has it.
	assert.Equal(t, "older/7", onlyRun(t, jobsClient(t, database)).ID)
}

// A database that holds an unfinished run of the workflow is refused: that
// run could do the older one's work.
func TestLeaveOlderRunUnfinished(t *testing.T) {
	// Given a run left queued.
	database := databaseSettings(postgrestest.Migrated(t))
	older := dbosutiltest.OlderRun{Queue: queue, Workflow: workflow, Input: map[string]any{"Number": 7}}
	dbosutiltest.LeaveOlderRun(t, database, older)
	test := &failureRecorder{TB: t}

	// When it is left again.
	dbosutiltest.LeaveOlderRun(test, database, older)

	// Then the test fails, saying what to delete.
	assert.True(t, test.failed, "LeaveOlderRun passed beside an unfinished run")
	assert.Contains(t, test.message(), "already holds an unfinished run of test.job")
	onlyRun(t, jobsClient(t, database))
}

// A database that holds a run of the workflow that a worker took and left
// is refused too.
func TestLeaveOlderRunPending(t *testing.T) {
	// Given a run left pending.
	database := databaseSettings(postgrestest.Migrated(t))
	older := dbosutiltest.OlderRun{
		Worker: "worker", Queue: queue, Workflow: workflow, Input: map[string]any{"Number": 7},
		Steps: []dbosutiltest.OlderStep{{Name: "first", Result: "one"}},
	}
	dbosutiltest.LeaveOlderRun(t, database, older)
	require.Equal(t, dbos.WorkflowStatusPending, onlyRun(t, jobsClient(t, database)).Status)
	test := &failureRecorder{TB: t}

	// When it is left again.
	dbosutiltest.LeaveOlderRun(test, database, older)

	// Then the test fails, saying what to delete.
	assert.True(t, test.failed, "LeaveOlderRun passed beside a pending run")
	assert.Contains(t, test.message(), "already holds an unfinished run of test.job")
}

// A database that holds a run under the ID is refused, ended or not: DBOS
// would drop the older run for it.
func TestLeaveOlderRunIDTaken(t *testing.T) {
	// Given a run under the ID that has ended.
	database := databaseSettings(postgrestest.Migrated(t))
	older := dbosutiltest.OlderRun{Queue: queue, Workflow: workflow, ID: "older/7", Input: map[string]any{"Number": 7}}
	dbosutiltest.LeaveOlderRun(t, database, older)
	worker := launch(t, database, "worker", input)
	result(t, worker, "older/7")
	test := &failureRecorder{TB: t}

	// When it is left again.
	dbosutiltest.LeaveOlderRun(test, database, older)

	// Then the test fails, saying what to delete.
	assert.True(t, test.failed, "LeaveOlderRun passed beside a run under the ID")
	assert.Contains(t, test.message(), "older/7")
	assert.Contains(t, test.message(), "delete this build's own run first")
}

// failureRecorder is a test that records a failure instead of ending, so a
// test can check that the helper fails and what it says.
type failureRecorder struct {
	testing.TB
	failed   bool
	messages []string
}

func (r *failureRecorder) Errorf(format string, args ...any) {
	r.failed = true
	r.messages = append(r.messages, fmt.Sprintf(format, args...))
}

func (r *failureRecorder) FailNow() { r.failed = true }

// message returns every failure message recorded, joined.
func (r *failureRecorder) message() string {
	return strings.Join(r.messages, "\n")
}
