// Package dbosutiltest leaves job runs in a test's database as an older
// build of amplop saved them, so a test can show that this build resumes
// them.
package dbosutiltest

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/logging"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

// What the older build saved and launched with. Literal, not the job kit's
// constants: a build that changes one of its own must fail to resume.
const (
	olderAppName = "amplop"
	olderVersion = "1"
)

const (
	// connectionName names the package's connections in pg_stat_activity.
	connectionName = "amplop older build"
	// poolSize is the size of the pool the client and the stand-in worker
	// share: the size of the pool DBOS opens by default.
	poolSize = 20
	// queuePoll is how often the stand-in worker looks in its queue. DBOS
	// saves it with a queue it has not saved before.
	queuePoll = 10 * time.Millisecond
	// stopTimeout bounds each stage of DBOS's shutdown.
	stopTimeout = 10 * time.Second
)

// OlderRun is one job run as an older build saved it. A test writes every
// value as a literal, or as a type it declares itself: this build's
// constants and types must not fill it in.
type OlderRun struct {
	// Worker is the name of the worker that took the run. The test starts
	// its own worker under the same name, which resumes the run. A run with
	// no steps and no wait was taken by no worker and needs none; one with
	// steps and an empty Worker is resumed by no worker the test starts, and
	// the test fails at its wait for jobs.
	Worker   string
	Queue    string
	Workflow string
	// ID is the run's workflow ID; empty for a job that names none.
	ID string
	// Input is the run's input as JSON has it: a map, a plain value, or a
	// struct the test declares.
	Input any
	// Steps are the steps the older build recorded, in order; none for a
	// run it only queued.
	Steps []OlderStep
	// Waiting says the older build began a durable wait after its steps.
	Waiting bool
	// Portable says the older build saved the run as DBOS's portable JSON,
	// as a build does whose enqueue of the job sets
	// [dbos.WithEnqueuePortableWorkflow].
	Portable bool
}

// OlderStep is one step an older build recorded: its name, and its result
// as JSON has it.
type OlderStep struct {
	Name   string
	Result any
}

// LeaveOlderRun saves run in database as an older build left it: queued
// under the application version "1", and, when run has steps or waits,
// taken by a stand-in worker that records them and stops, which leaves the
// run pending for the next worker of that name. It fails the test when the
// database already holds an unfinished run of the workflow, or a run with
// the ID: this build's own run would then do the work, so the test deletes
// that one first, found by this build's own name for it. Call it before
// this build's worker starts and before any other run waits on the queue:
// it cannot see a run that has ended, and the stand-in takes every run
// waiting on its queue, leaving one of another workflow pending under its
// name.
func LeaveOlderRun(t testing.TB, database postgres.Settings, run OlderRun) {
	t.Helper()
	logger := logging.New(t.Output())

	// 1. Open a DBOS client on a pool of its own.
	pool, err := postgres.OpenDBOS(t.Context(), database, connectionName, poolSize)
	require.NoError(t, err)
	defer pool.Close()
	client, err := dbos.NewClient(t.Context(), dbos.ClientConfig{SystemDBPool: pool, AppName: olderAppName, Logger: logger})
	require.NoError(t, err)
	defer func() { assert.NoError(t, dbos.Shutdown(client, stopTimeout)) }()

	// 2. Refuse a database whose unfinished run of the workflow would do the
	// work in the older run's place.
	unfinished, err := dbos.ListWorkflows(client, dbos.WithFilterName(run.Workflow),
		dbos.WithFilterStatus(dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued),
		dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	require.NoError(t, err)
	if len(unfinished) > 0 {
		require.FailNow(t, fmt.Sprintf("the database already holds an unfinished run of %s, %s: delete this build's own run first",
			run.Workflow, unfinished[0].ID))
		// A test that records failures instead of ending goes on past FailNow.
		return
	}

	// 3. Queue the run. DBOS answers a second run under an ID with a handle
	// to the first and no error, unless told to refuse it.
	options := []dbos.EnqueueOption{dbos.WithEnqueueApplicationVersion(olderVersion)}
	if run.ID != "" {
		options = append(options, dbos.WithEnqueueWorkflowID(run.ID),
			dbos.WithEnqueueWorkflowIDReusePolicy(dbos.WorkflowIDReusePolicyReject))
	}
	if run.Portable {
		options = append(options, dbos.WithEnqueuePortableWorkflow())
	}
	_, err = dbos.Enqueue[any](client, run.Queue, run.Workflow, run.Input, options...)
	if err != nil {
		require.NoError(t, err, "queue the older build's run: if its ID is taken, delete this build's own run first")
		return
	}
	if len(run.Steps) == 0 && !run.Waiting {
		return
	}

	// 4. Let a stand-in worker take the run, record what the older build had,
	// and stop.
	leaveTaken(t, pool, logger, run)
}

// leaveTaken has a stand-in worker named run.Worker, on pool, take the
// queued run, record run.Steps and the wait, and stop while the run goes
// on. It logs to logger, and fails the test if the stand-in does not get
// that far.
func leaveTaken(t testing.TB, pool *pgxpool.Pool, logger *slog.Logger, run OlderRun) {
	t.Helper()

	standIn, err := dbos.NewContext(t.Context(), dbos.Config{
		AppName:            olderAppName,
		SystemDBPool:       pool,
		ApplicationVersion: olderVersion,
		ExecutorID:         run.Worker,
		Logger:             logger,
		SkipMigrations:     true,
	})
	require.NoError(t, err)
	stop := sync.OnceFunc(func() { assert.NoError(t, dbos.Shutdown(standIn, stopTimeout)) })
	defer stop()

	recorded := make(chan struct{})
	older := func(ctx dbos.Context, _ any) (any, error) {
		for _, step := range run.Steps {
			_, err := dbos.RunAsStep(ctx, func(context.Context) (any, error) {
				return step.Result, nil
			}, dbos.WithStepName(step.Name))
			if err != nil {
				return nil, err
			}
		}
		if run.Waiting {
			// A millisecond, not the older build's wait: the resumed run
			// sleeps until the saved wake-up time.
			if _, err := dbos.Sleep(ctx, time.Millisecond); err != nil {
				return nil, err
			}
		}
		close(recorded)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	dbos.RegisterWorkflow(standIn, older, dbos.WithWorkflowName(run.Workflow))
	_, err = dbos.RegisterQueue(standIn, run.Queue,
		dbos.WithQueueBasePollingInterval(queuePoll), dbos.WithQueueOnConflict(dbos.QueueConflictNeverUpdate))
	require.NoError(t, err)
	// Without it the stand-in would take from every queue.
	dbos.ListenQueues(standIn, run.Queue)
	require.NoError(t, dbos.Launch(standIn))

	postgrestest.Receive(t, recorded, "the older build's stand-in did not take the run: does another worker on this database take from its queue?")
	stop()
}
