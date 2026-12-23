package apitests

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// The wait for jobs fails on a run that ended in error, here one cancelled
// before a worker took it, unless the test expects it.
func TestWaitForJobsFailed(t *testing.T) {
	t.Parallel()
	cancelled := func() *servertest.Deployment {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		askResetLink(t, deployment, api, "kate@example.org")
		require.NoError(t, dbos.CancelWorkflow(deployment.Jobs(t), runStatus(t, deployment, resetLinkWorkflow).ID))
		return deployment
	}
	unexpected, expected := cancelled(), cancelled()

	check := record(t, func(t testing.TB) { unexpected.WaitForJobs(t) })
	checkExpected := record(t, func(t testing.TB) { expected.WaitForJobs(t, resetLinkWorkflow) })

	assert.True(t, check.Failed(), "the wait passed a run that ended in error")
	assert.Contains(t, check.Messages(), resetLinkWorkflow)
	assert.False(t, checkExpected.Failed(), checkExpected.Messages())
}

// The wait for jobs names why a run ended in error, here a password changed
// notice whose every send is refused.
func TestWaitForJobsFailedReason(t *testing.T) {
	t.Parallel()

	// Given a completed reset whose notice the mail server never takes.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	resetBeforeNotice(t, deployment, api, &noticeServer{refuse: func(string, int) bool { return true }})

	// When a test waits for its jobs.
	check := record(t, func(t testing.TB) { deployment.WaitForJobs(t) })

	// Then the wait fails with the run's own error.
	assert.True(t, check.Failed(), "the wait passed a run that ended in error")
	assert.Contains(t, check.Messages(), "password changed notice not sent")
}

// The wait for jobs fails, naming the run, when a run stays unfinished,
// e.g. with no worker to run it.
func TestWaitForJobsStuck(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	askResetLink(t, deployment, api, "kate@example.org")

	check := record(t, func(t testing.TB) { deployment.WaitForJobs(t) })

	assert.True(t, check.Failed())
	assert.Contains(t, check.Messages(), resetLinkWorkflow)
}

// A run that ended in error and that no wait for jobs reported fails the
// test when the test ends. A run the test expected does not, nor one still
// unfinished, nor one that a worker's stop or crash cut: DBOS leaves those
// pending, for a worker under the name to resume.
func TestJobsFailedAtEnd(t *testing.T) {
	t.Parallel()
	// A reset link job, waiting for the member's row when cut is given.
	linkJob := func(t testing.TB, cut func(t testing.TB, worker *servertest.Copy)) *servertest.Deployment {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		askResetLink(t, deployment, api, servertest.MemberEmail)
		if cut == nil {
			return deployment
		}
		holder, err := deployment.DB.Begin(t.Context())
		require.NoError(t, err)
		_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
		require.NoError(t, err)
		worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the link job did not wait for the member's row")
		cut(t, worker)
		require.NoError(t, holder.Rollback(t.Context()))
		return deployment
	}
	cancel := func(t testing.TB, deployment *servertest.Deployment) {
		runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(resetLinkWorkflow))
		require.NoError(t, err)
		require.Len(t, runs, 1)
		require.NoError(t, dbos.CancelWorkflow(deployment.Jobs(t), runs[0].ID))
	}
	cases := []struct {
		name   string
		test   func(t testing.TB)
		failed bool
	}{
		{"failed", func(t testing.TB) { cancel(t, linkJob(t, nil)) }, true},
		{"failed and expected", func(t testing.TB) {
			deployment := linkJob(t, nil)
			cancel(t, deployment)
			deployment.WaitForJobs(t, resetLinkWorkflow)
		}, false},
		{"unfinished", func(t testing.TB) { deployment := linkJob(t, nil); deployment.Jobs(t) }, false},
		{"cut by a stop", func(t testing.TB) { linkJob(t, func(t testing.TB, worker *servertest.Copy) { worker.Stop(t) }) }, false},
		{"cut by a crash", func(t testing.TB) { linkJob(t, func(t testing.TB, worker *servertest.Copy) { worker.Crash(t) }) }, false},
	}
	checks := make([]*failureRecorder, len(cases))

	t.Run("cases", func(t *testing.T) {
		for i, c := range cases {
			t.Run(c.name, func(t *testing.T) {
				t.Parallel()
				checks[i] = &failureRecorder{TB: t}
				c.test(checks[i])
			})
		}
	})

	for i, c := range cases {
		if c.failed {
			assert.True(t, checks[i].Failed(), "%s: the test passed with a run that failed", c.name)
			assert.Contains(t, checks[i].Messages(), resetLinkWorkflow, c.name)
			continue
		}
		assert.False(t, checks[i].Failed(), "%s: %s", c.name, checks[i].Messages())
	}
}
