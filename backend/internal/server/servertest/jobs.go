package servertest

import (
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/util/microtime"
)

// jobsWait bounds [Deployment.WaitForJobs]. With [testJobs]' waits a job
// ends in well under a second; the bound decides how long a stuck one
// takes to fail its test.
const jobsWait = 10 * time.Second

// Job states in DBOS's tables.
var (
	unfinished = []dbos.WorkflowStatusType{dbos.WorkflowStatusPending, dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusDelayed}
	failed     = []dbos.WorkflowStatusType{dbos.WorkflowStatusError, dbos.WorkflowStatusCancelled, dbos.WorkflowStatusMaxRecoveryAttemptsExceeded}
)

// WaitForJobs waits until no job run on the test's database is unfinished,
// including the runs that other runs start, and fails the test if one is
// still unfinished after jobsWait, naming it. A copy that runs jobs must
// be running ([Worker] or [All]). It also fails the test if a run ended in
// error, unless its workflow is one of expectedFailures, e.g.
// "amplop.password-reset-link"; a failed run is reported once, here or
// when the test ends ([NewDeployment]).
//
// A run that sleeps, e.g. the send job waiting before it looks for an
// unanswered message, holds it for its sleep on the real clock, which the
// test's clock does not shorten.
func (d *Deployment) WaitForJobs(t testing.TB, expectedFailures ...string) {
	t.Helper()
	client, err := d.jobs()
	require.NoError(t, err)
	require.NoError(t, waitForJobs(client, jobsWait))
	d.reportFailedRuns(t, client, expectedFailures)
}

// reportFailedRuns fails t for each job run through client that ended in
// error and that the deployment has not reported before, unless its
// workflow is one of expected. Every such run counts as reported after.
func (d *Deployment) reportFailedRuns(t testing.TB, client dbos.Client, expected []string) {
	t.Helper()
	runs, err := dbos.ListWorkflows(client, dbos.WithFilterStatus(failed...), dbos.WithFilterLoadInput(false))
	require.NoError(t, err)
	d.mu.Lock()
	var report []dbos.WorkflowStatus
	for _, run := range runs {
		if d.accepted[run.ID] {
			continue
		}
		d.accepted[run.ID] = true
		if !slices.Contains(expected, run.Name) {
			report = append(report, run)
		}
	}
	d.mu.Unlock()
	for _, run := range report {
		t.Errorf("job run %s of %s ended %s: %v", run.ID, run.Name, run.Status, run.Error)
	}
}

// closeJobs fails the deployment's test for each job run that ended in
// error and that no [Deployment.WaitForJobs] reported, then closes the
// kit's DBOS client. It does nothing if the client was never opened, as
// a worker's launch, [Deployment.Jobs], and [Deployment.WaitForJobs] open
// it: without a worker no run ends, and without the client the test
// cancelled none. Once it has run, the client stays closed.
//
// DESIGN: it runs after every copy has stopped, and reads only runs that
// ended in error, never unfinished ones. A run that a stop or a crash cut
// stays pending: DBOS records no outcome for a workflow its own shutdown
// cancels, and a crashed copy can write nothing.
func (d *Deployment) closeJobs() {
	d.jobsOnce.Do(func() { d.jobsErr = errors.New("servertest: the deployment's test has ended") })
	if d.jobsClient == nil {
		return
	}
	defer dbosShutdown(d.jobsClient)
	d.reportFailedRuns(d.t, d.jobsClient.DBOS(), nil)
}

// failedRuns returns an error naming every job run through client that
// ended in error, or DBOS's error, or nil.
func failedRuns(client dbos.Client) error {
	runs, err := dbos.ListWorkflows(client, dbos.WithFilterStatus(failed...), dbos.WithFilterLoadInput(false))
	if err != nil {
		return err
	}
	var errs []error
	for _, run := range runs {
		errs = append(errs, fmt.Errorf("job run %s of %s ended %s: %v", run.ID, run.Name, run.Status, run.Error))
	}
	return errors.Join(errs...)
}

// dbosShutdown closes client, which the kit opened.
func dbosShutdown(client *dbosutil.Client) {
	_ = client.Close()
}

// waitForJobs waits through client until no job run is unfinished, and
// returns an error naming those still unfinished after wait, or DBOS's
// error.
func waitForJobs(client dbos.Client, wait time.Duration) error {
	deadline := microtime.Now().Add(wait)
	for {
		runs, err := dbos.ListWorkflows(client, dbos.WithFilterStatus(unfinished...), dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
		if err != nil {
			return err
		}
		if len(runs) == 0 {
			return nil
		}
		left := time.Until(deadline)
		if left <= 0 {
			stuck := make([]string, 0, len(runs))
			for _, run := range runs {
				stuck = append(stuck, fmt.Sprintf("%s of %s (%s)", run.ID, run.Name, run.Status))
			}
			return fmt.Errorf("job runs still unfinished after %s: %s", wait, strings.Join(stuck, ", "))
		}
		// A run's result comes at its end, error or not; the list above,
		// read again, says whether it started others.
		for _, run := range runs {
			// GetResult reads a timeout of 0 or less as no timeout at all.
			remaining := time.Until(deadline)
			if remaining <= 0 {
				break
			}
			handle, err := dbos.RetrieveWorkflow[any](client, run.ID)
			if err != nil {
				return err
			}
			_, _ = handle.GetResult(dbos.WithHandleTimeout(remaining), dbos.WithHandlePollingInterval(10*time.Millisecond))
		}
	}
}
