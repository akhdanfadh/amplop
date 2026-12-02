package apitests

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/servertest"
)

// The wait for jobs fails on a run that ended in error, here one cancelled
// before a worker took it, unless the test expects it.
func TestWaitForJobsFailed(t *testing.T) {
	t.Parallel()
	cancelled := func() *servertest.App {
		app := servertest.Start(t, servertest.Options{})
		askResetLink(t, app, "kate@example.org")
		require.NoError(t, dbos.CancelWorkflow(app.Jobs(t), runStatus(t, app, resetLinkWorkflow).ID))
		return app
	}
	unexpected, expected := cancelled(), cancelled()

	check := record(t, func(t testing.TB) { unexpected.WaitForJobs(t) })
	checkExpected := record(t, func(t testing.TB) { expected.WaitForJobs(t, resetLinkWorkflow) })

	assert.True(t, check.Failed(), "the wait passed a run that ended in error")
	assert.Contains(t, check.Messages(), resetLinkWorkflow)
	assert.False(t, checkExpected.Failed(), checkExpected.Messages())
}

// The wait for jobs fails, naming the run, when a run stays unfinished,
// e.g. with no worker to run it.
func TestWaitForJobsStuck(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{})
	askResetLink(t, app, "kate@example.org")

	check := record(t, func(t testing.TB) { app.WaitForJobs(t) })

	assert.True(t, check.Failed())
	assert.Contains(t, check.Messages(), resetLinkWorkflow)
}
