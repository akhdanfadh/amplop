package servertest

import (
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// limit is the limit the tests here give [waitForJobs]: short, so they end
// soon, and yet far longer than a loaded machine takes to end one run.
const limit = 3 * time.Second

// jobsClient returns a client on a new database.
func jobsClient(t *testing.T) *dbosutil.Client {
	t.Helper()
	client, err := newJobsClient(postgrestest.Migrated(t))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	return client
}

// jobRuns returns a client on a new database, and a function that queues a
// run there and returns its ID. No worker takes the runs, so each stays
// unfinished until the test cancels it, which ends it.
func jobRuns(t *testing.T) (dbos.Client, func() (string, error)) {
	t.Helper()
	client := jobsClient(t)
	return client.DBOS(), func() (string, error) {
		handle, err := dbos.Enqueue[any](client.DBOS(), "test", "test.run", struct{}{})
		if err != nil {
			return "", err
		}
		return handle.GetWorkflowID(), nil
	}
}

// startWait starts [waitForJobs] with [limit], and returns where its result
// arrives.
func startWait(client dbos.Client) <-chan error {
	done := make(chan error, 1)
	go func() { done <- waitForJobs(client, limit) }()
	return done
}

// Runs that end one after another pass the wait, however long they take
// together.
func TestWaitForJobsMoving(t *testing.T) {
	t.Parallel()

	// Given a queue that always holds a run.
	client, queue := jobRuns(t)
	next, err := queue()
	require.NoError(t, err)
	start := microtime.Now()
	done := startWait(client)

	// When its runs end one by one until well past the limit.
	for time.Since(start) < limit+limit/2 {
		current := next
		next, err = queue()
		require.NoError(t, err)
		require.NoError(t, dbos.CancelWorkflow(client, current))
		select {
		case err := <-done:
			require.FailNow(t, "the wait ended while runs were ending", "%v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	require.NoError(t, dbos.CancelWorkflow(client, next))

	// Then the wait ends well, with the last of them.
	require.NoError(t, postgrestest.Receive(t, done))
}

// A run that was queued and ended between two looks counts as ended, though
// no look saw it unfinished.
func TestWaitForJobsUnseen(t *testing.T) {
	t.Parallel()

	// Given a run that hangs.
	client := jobsClient(t)
	hangs, err := dbos.Enqueue[any](client.DBOS(), "test", "test.run", struct{}{})
	require.NoError(t, err)
	start := microtime.Now()
	done := startWait(client.DBOS())

	// When others are queued and ended in one transaction each, until well past
	// the limit.
	for time.Since(start) < limit+limit/2 {
		require.NoError(t, client.Tx(t.Context(), func(tx pgx.Tx) error {
			run, err := dbos.Enqueue[any](client.DBOS(), "test", "test.run", struct{}{}, dbosutil.InTx(t.Context(), tx)...)
			if err != nil {
				return err
			}
			_, err = tx.Exec(t.Context(), "UPDATE dbos.workflow_status SET status = $2 WHERE workflow_uuid = $1", run.GetWorkflowID(), string(dbos.WorkflowStatusCancelled))
			return err
		}))
		select {
		case err := <-done:
			require.FailNow(t, "the wait ended while runs were ending", "%v", err)
		case <-time.After(50 * time.Millisecond):
		}
	}
	require.NoError(t, dbos.CancelWorkflow(client.DBOS(), hangs.GetWorkflowID()))

	// Then the wait went on, and ends well once the one that hung ended.
	require.NoError(t, postgrestest.Receive(t, done))
}

// Runs that cannot be read fail the wait, rather than pass as none left.
func TestWaitForJobsUnread(t *testing.T) {
	t.Parallel()

	// Given a database without the table that holds the runs.
	client := jobsClient(t)
	require.NoError(t, client.Tx(t.Context(), func(tx pgx.Tx) error {
		_, err := tx.Exec(t.Context(), "ALTER TABLE dbos.workflow_status RENAME TO gone")
		return err
	}))

	// When a test waits for its jobs.
	err := postgrestest.Receive(t, startWait(client.DBOS()))

	// Then the wait fails with the database's error.
	require.ErrorContains(t, err, "workflow_status")
}

// A run that hangs fails the wait by name, though another run ended while it
// waited.
func TestWaitForJobsHung(t *testing.T) {
	t.Parallel()

	// Given two runs.
	client, queue := jobRuns(t)
	ends, err := queue()
	require.NoError(t, err)
	hangs, err := queue()
	require.NoError(t, err)

	// When one ends and the other does not.
	done := startWait(client)
	require.NoError(t, dbos.CancelWorkflow(client, ends))

	// Then the wait names the one that hangs.
	err = postgrestest.Receive(t, done)
	require.ErrorContains(t, err, "no job run ended for "+limit.String())
	require.ErrorContains(t, err, hangs)
	assert.NotContains(t, err.Error(), ends)
}

// Runs that are only queued, e.g. by a run that hangs, do not keep the wait
// going.
func TestWaitForJobsQueueing(t *testing.T) {
	t.Parallel()

	// Given a run that does not end.
	client, queue := jobRuns(t)
	hangs, err := queue()
	require.NoError(t, err)

	// When others are queued for as long as the wait goes on.
	done, stop, stopped := startWait(client), make(chan struct{}), make(chan error, 1)
	go func() {
		for {
			select {
			case <-stop:
				stopped <- nil
				return
			case <-time.After(50 * time.Millisecond):
				if _, err := queue(); err != nil {
					stopped <- err
					return
				}
			}
		}
	}()
	err = postgrestest.Receive(t, done)
	close(stop)
	require.NoError(t, postgrestest.Receive(t, stopped))

	// Then it fails all the same.
	assert.ErrorContains(t, err, hangs)
}
