package apitests

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
	"amplop/internal/server/servertest"
)

// startsHeld are the tables that hold a worker's start of its background
// work, by where they hold it.
var startsHeld = map[string]string{
	"while its first schedules are saved": "dbos.workflow_schedules",
	"while its queues are saved":          "dbos.queues",
	"while DBOS launches":                 "dbos.application_versions",
}

// A copy asked to stop while its background work starts stops with no failure
// and no session left, though the database does not answer the start.
func TestStopDuringLaunch(t *testing.T) {
	t.Parallel()
	for name, table := range startsHeld {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a worker whose start waits for the database.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			takeLocks(t, deployment, "LOCK TABLE "+table+" IN ACCESS EXCLUSIVE MODE")
			worker := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker dbos worker", "the worker's start did not wait")

			// When it is asked to stop.
			worker.Stop(t)

			// Then it stopped as a copy that was not ready does.
			assert.Contains(t, worker.Logs(), `msg="stopped before amplop was ready"`)
			requireNoWorkerSessions(t, deployment, "worker")
		})
	}
}

// launchHeldAt launches a copy in the role api, and returns it once its start
// waits for the database as it opens the connections that show as session, e.g.
// its DBOS client's. The start waits until the test ends.
//
// DESIGN: a lock taken before the launch holds an earlier step, as each step
// that opens the database reads the table oldest_program before it goes on. So
// the test holds that table and lets the start go on one step at a time: while a step
// waits, a new lock queues behind it, and only then is the old one let go.
// PostgreSQL grants the waiting step first, then the new lock, which the next
// step meets.
func launchHeldAt(t *testing.T, deployment *servertest.Deployment, session string) *servertest.Copy {
	t.Helper()
	const lock = "LOCK TABLE oldest_program IN ACCESS EXCLUSIVE MODE"
	held := takeLocks(t, deployment, lock)
	t.Cleanup(func() { held.Rollback(context.Background()) }) //nolint:errcheck // Its error only says the transaction already ended.
	started := deployment.LaunchCopy(t, servertest.CopyOptions{})
	for waitingSession(t, deployment) != session {
		var next pgx.Tx
		locked := postgrestest.Blocked(t, deployment.DB, func() (err error) {
			if next, err = deployment.DB.Begin(t.Context()); err != nil {
				return err
			}
			_, err = next.Exec(t.Context(), lock)
			return err
		}, "the next lock did not queue")
		require.NoError(t, held.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, locked, "the next lock was not granted"))
		held = next
	}
	return started
}

// waitingSession waits until a session of the deployment's database waits for
// a lock, and returns the session's application_name.
func waitingSession(t *testing.T, deployment *servertest.Deployment) string {
	t.Helper()
	const query = `
SELECT application_name FROM pg_stat_activity
WHERE datname = current_database() AND wait_event_type = 'Lock' AND backend_type = 'client backend'
LIMIT 1`
	var name string
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		require.NoError(collect, deployment.DB.QueryRow(t.Context(), query).Scan(&name))
	}, time.Minute, 5*time.Millisecond, "no session waits for a lock")
	return name
}

// A copy asked to stop between its update of the database and its jobs, here
// while it opens its DBOS client, stops with no failure, though the database
// does not answer.
func TestStopDuringClientOpening(t *testing.T) {
	t.Parallel()
	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	started := launchHeldAt(t, deployment, "amplop api dbos client")

	// When
	started.Stop(t)

	// Then it stopped as a copy that was not ready does.
	assert.Contains(t, started.Logs(), `msg="stopped before amplop was ready"`)
}

// A copy that loses its name while DBOS launches stops with
// [server.ErrLockLost], though the database does not answer the launch.
func TestNameLostDuringLaunch(t *testing.T) {
	t.Parallel()
	// Given a worker whose launch waits for the database.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	takeLocks(t, deployment, "LOCK TABLE dbos.application_versions IN ACCESS EXCLUSIVE MODE")
	worker := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker dbos worker", "the worker's launch did not wait")

	// When the session that holds its name ends.
	loseName(t, deployment, "worker")

	// Then it ends by itself, and never launched.
	require.ErrorIs(t, worker.WaitExit(t), server.ErrLockLost)
	assert.NotContains(t, worker.Logs(), "DBOS launched")
}
