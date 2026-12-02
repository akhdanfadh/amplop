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
// still unfinished after jobsWait, naming it. A worker copy must be
// running ([Worker]). It also fails the test if a run ended in error,
// unless its workflow is one of expectedFailures, e.g.
// "amplop.password-reset-link"; a failed run is reported once.
//
// A run that sleeps, e.g. the send job waiting before it looks for an
// unanswered message, holds it for its sleep on the real clock, which the
// test's clock does not shorten.
func (d *Deployment) WaitForJobs(t testing.TB, expectedFailures ...string) {
	t.Helper()
	client, err := d.jobs()
	require.NoError(t, err)
	require.NoError(t, waitForJobs(client, jobsWait))

	runs, err := dbos.ListWorkflows(client, dbos.WithFilterStatus(failed...), dbos.WithFilterLoadInput(false))
	require.NoError(t, err)
	d.mu.Lock()
	var report []dbos.WorkflowStatus
	for _, run := range runs {
		if d.accepted[run.ID] {
			continue
		}
		d.accepted[run.ID] = true
		if !slices.Contains(expectedFailures, run.Name) {
			report = append(report, run)
		}
	}
	d.mu.Unlock()
	for _, run := range report {
		t.Errorf("job run %s of %s ended %s: %v", run.ID, run.Name, run.Status, run.Error)
	}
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

// dbosShutdown closes client, which the kit opened, giving it stopWait.
func dbosShutdown(client dbos.Client) {
	_ = dbos.Shutdown(client, stopWait)
}

// waitForJobs waits through client until no job run is unfinished, and
// returns an error naming those still unfinished after wait, or DBOS's
// error.
func waitForJobs(client dbos.Client, wait time.Duration) error {
	deadline := time.Now().Add(wait)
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
