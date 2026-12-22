package mailjobs

import (
	"context"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

// olderRun is a run as an older build saved it. A test writes every value
// as a literal, or as a type it declares itself, so that none of this
// build's constants or types fills it in.
type olderRun struct {
	// Worker is the name of the stand-in worker that takes the run; the
	// test starts its own worker under the same name, which resumes it.
	Worker   string
	Queue    string
	Workflow string
	// ID is the run's workflow ID; empty for a job that names none.
	ID string
	// Input is the run's input as JSON has it: a map, a plain value, or a
	// struct the test declares.
	Input any
	// Steps are the steps the older build recorded, in order.
	Steps []olderStep
	// Waiting says the older build then began a durable wait.
	Waiting bool
}

// olderStep is one step an older build recorded: its name, and its result
// as JSON has it.
type olderStep struct {
	Name   string
	Result any
}

// leaveOlderRun saves run in database under application version "1" and,
// when it has steps or a wait, has a stand-in worker take it, record them,
// and stop while the run goes on, which leaves it pending for the next
// worker of that name. The test first deletes the run this build saved for
// the same work, with [deleteOwnRun], or that one would do the work.
func leaveOlderRun(t testing.TB, database postgres.Settings, run olderRun) {
	t.Helper()

	// 1. Queue the run.
	kit, err := dbosutil.NewClient(t.Context(), database, "amplop test", discard)
	require.NoError(t, err)
	defer func() { assert.NoError(t, kit.Close()) }()
	options := []dbos.EnqueueOption{dbos.WithEnqueueApplicationVersion("1")}
	if run.ID != "" {
		options = append(options, dbos.WithEnqueueWorkflowID(run.ID))
	}
	_, err = dbos.Enqueue[any](kit.DBOS(), run.Queue, run.Workflow, run.Input, options...)
	require.NoError(t, err)
	if len(run.Steps) == 0 && !run.Waiting {
		return
	}

	// 2. Build a stand-in whose workflow records what the older build's did.
	settings := dbosutil.DefaultSettings()
	settings.PauseSchedules = true
	standIn, err := dbosutil.NewWorker(database, "amplop test", run.Worker, settings, discard)
	require.NoError(t, err)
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
			// A resumed run sleeps until the wake-up time saved here, so a
			// short wait keeps the test short.
			if _, err := dbos.Sleep(ctx, time.Millisecond); err != nil {
				return nil, err
			}
		}
		close(recorded)
		<-ctx.Done()
		return nil, ctx.Err()
	}
	dbos.RegisterWorkflow(standIn.Context(), older, dbos.WithWorkflowName(run.Workflow))
	require.NoError(t, standIn.AddQueue(run.Queue, dbos.QueueConflictNeverUpdate))
	require.NoError(t, standIn.Listen(run.Queue))

	// 3. Let it take the run and stop, which leaves the run pending.
	require.NoError(t, standIn.Launch())
	postgrestest.Receive(t, recorded, "the older build's stand-in did not take the run")
	require.NoError(t, standIn.Shutdown())
}

// deleteOwnRun deletes the one run in database of workflow, this build's
// own name for it, so that the run [leaveOlderRun] then saves does the work
// in its place. DBOS answers a second run under a saved ID with the first
// and no error, and runs one without an ID beside it.
func deleteOwnRun(t testing.TB, database postgres.Settings, workflow string) {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), database, "amplop test", discard)
	require.NoError(t, err)
	defer func() { assert.NoError(t, kit.Close()) }()

	saved, err := dbos.ListWorkflows(kit.DBOS(), dbos.WithFilterName(workflow))
	require.NoError(t, err)
	require.Len(t, saved, 1)
	require.NoError(t, dbos.DeleteWorkflows(kit.DBOS(), []string{saved[0].ID}))
	left, err := dbos.ListWorkflows(kit.DBOS(), dbos.WithFilterName(workflow))
	require.NoError(t, err)
	require.Empty(t, left)
}
