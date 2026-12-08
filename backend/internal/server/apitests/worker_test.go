package apitests

import (
	"bytes"
	"fmt"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	amplopdbos "amplop/internal/dbos"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// workerSessions counts the sessions of amplop's own pool of the worker
// with id on the test's database.
func workerSessions(t *testing.T, deployment *servertest.Deployment, id string) int64 {
	t.Helper()
	var n int64
	err := deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1", "amplop worker "+id).Scan(&n)
	require.NoError(t, err)
	return n
}

// A worker copy under an ID another copy holds fails the test, as two
// workers under one ID would each resume the other's runs; a worker under
// another ID starts. An ID is free again once its holder has stopped
// cleanly.
func TestWorkerIDHeld(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	first := deployment.StartCopy(t, workerOptions)

	second := record(t, func(t testing.TB) { deployment.LaunchCopy(t, workerOptions) })
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker, Settings: map[string]string{"AMPLOP_WORKER_ID": "other"}})
	first.Stop(t)
	deployment.StartCopy(t, workerOptions)

	assert.True(t, second.Failed(), "a second worker took a held ID")
	assert.Contains(t, second.Messages(), `worker ID "worker" is held by copy 1 (worker "worker", http://`)
}

// A worker whose stop left DBOS work running, here a Gmail send whose
// reply is held past DBOS's wait for it, keeps its ID: the stop fails,
// and so does a new worker under the ID, naming the reason, as the send
// goes on in the test's process.
func TestWorkerIDHeldAfterUnfinishedStop(t *testing.T) {
	t.Parallel()

	// Given a member's message whose send reached Gmail, its reply held.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	held := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/messages/send")
	sendMessage(t, api, member, account, "Held")
	held.Accepted(t)

	// When the worker stops while Gmail holds the reply, and a new worker
	// starts under its ID.
	stopped := record(t, func(t testing.TB) { worker.Stop(t) })
	restarted := record(t, func(t testing.TB) { deployment.LaunchCopy(t, workerOptions) })
	held.Release(t)

	// Then both fail: DBOS left the send running.
	assert.True(t, stopped.Failed(), "the stop passed with the send still running")
	assert.Contains(t, stopped.Messages(), amplopdbos.ErrShutdownUnfinished.Error())
	assert.True(t, restarted.Failed(), "a worker took the ID while the send ran on")
	assert.Contains(t, restarted.Messages(), `worker ID "worker" is held: copy 2 (worker "worker", http://`)
	assert.Contains(t, restarted.Messages(), amplopdbos.ErrShutdownUnfinished.Error())
}

// A worker runs the jobs a request saved, and once stopped, its run having
// returned nil, amplop's own pool, named "amplop worker worker", holds no
// connection to the database. DBOS's pools are named "amplop" for serve
// and the worker alike, so they cannot be told apart.
func TestWorkerStop(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	askResetLink(t, deployment, api, "kate@example.org")
	deployment.WaitForJobs(t)
	require.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)

	worker.Stop(t)

	assert.Equal(t, int64(0), workerSessions(t, deployment, "worker"))
}

// A crashed worker leaves the job it was running unfinished; a new worker
// under its ID resumes the job and ends it, dating the link's message
// by the deployment's clock.
func TestWorkerCrashAndResume(t *testing.T) {
	t.Parallel()

	// Given system email on a mail server of the test's own, and the
	// member's reset link job blocked by the member's row, which the test
	// holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	askResetLink(t, deployment, api, servertest.MemberEmail)
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the link job did not wait for the member's row")

	// When the worker crashes, the row is let go, the clock moves on, so
	// the message's date tells it from real time, and a new worker starts
	// under the ID.
	worker.Crash(t)
	require.Equal(t, dbos.WorkflowStatusPending, runStatus(t, deployment, resetLinkWorkflow).Status)
	require.NoError(t, holder.Rollback(t.Context()))
	deployment.Clock.Advance(time.Minute)
	deployment.StartCopy(t, workerOptions)

	// Then the new worker sends the link, dated by the clock.
	deployment.WaitForJobs(t)
	run := runStatus(t, deployment, resetLinkWorkflow)
	assert.Equal(t, dbos.WorkflowStatusSuccess, run.Status)
	assert.Equal(t, "worker", run.ExecutorID)
	require.Len(t, mailServer.Messages(), 1)
	assert.Equal(t, servertest.MemberEmail, mailServer.Messages()[0].To)
	message, err := mail.ReadMessage(bytes.NewReader(mailServer.Messages()[0].Data))
	require.NoError(t, err)
	date, err := message.Header.Date()
	require.NoError(t, err)
	assert.Equal(t, deployment.Clock.Now(), date.UTC())
}

// The worker counts by the test's clock: the hourly cleanup, fired by the
// test while its schedule stays paused, deletes a reset request's attempt
// only once the clock has moved past the time attempts are kept.
func TestWorkerClock(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	askResetLink(t, deployment, api, "kate@example.org")
	deployment.WaitForJobs(t)
	cleanup := func() {
		_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), "amplop.cleanup.hourly")
		require.NoError(t, err)
		deployment.WaitForJobs(t)
	}

	cleanup()
	kept := attempts(t, deployment)
	deployment.Clock.Advance(25 * time.Hour)
	cleanup()

	assert.Equal(t, int64(1), kept, "the cleanup deleted a fresh attempt")
	assert.Equal(t, int64(0), attempts(t, deployment), "the cleanup kept an expired attempt")
	schedule, err := dbos.GetSchedule(deployment.Jobs(t), "amplop.cleanup.hourly")
	require.NoError(t, err)
	assert.Equal(t, dbos.ScheduleStatusPaused, schedule.Status)
}

// attempts counts the saved password reset attempts.
func attempts(t *testing.T, deployment *servertest.Deployment) int64 {
	t.Helper()
	var n int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM password_reset_attempts").Scan(&n))
	return n
}

// The worker waits and retries as the kit's jobs say, in milliseconds: a
// reset link whose mail server does not answer, as the template's does
// not, is retried until the account's link limit stops it, within the
// wait for jobs.
func TestWorkerJobs(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	askResetLink(t, deployment, api, servertest.MemberEmail)

	deployment.WaitForJobs(t)

	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)
	// The kit keeps amplop's number of attempts; DBOS logs each retry.
	last := amplopdbos.DefaultJobs().LinkRetries.Attempts
	assert.Contains(t, deployment.Logs(), fmt.Sprintf(`step_name="send link" retry=%d`, last))
}

// A worker saves each schedule, by its name and cron, and every one stays
// paused, so none fires during a test on its own, also once a second
// worker starts on the saved schedules.
func TestSchedulesPaused(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	deployment.StartCopy(t, workerOptions).Stop(t)
	deployment.StartCopy(t, workerOptions)

	schedules, err := dbos.ListSchedules(deployment.Jobs(t))
	require.NoError(t, err)

	crons := map[string]string{}
	for _, schedule := range schedules {
		crons[schedule.ScheduleName] = schedule.Schedule
		assert.Equal(t, dbos.ScheduleStatusPaused, schedule.Status, schedule.ScheduleName)
	}
	assert.Equal(t, map[string]string{
		"amplop.cleanup.hourly":          "0 0 * * * *",
		"amplop.sync.minutely":           "0 * * * * *",
		"amplop.message-bodies.minutely": "0 * * * * *",
		"amplop.search-rebuild.nightly":  "0 0 3 * * *",
	}, crons)
}

// A worker that crashes while Gmail takes a message, its reply on the way,
// leaves the message sending: unlike a stop, which lets the send save its
// answer, nothing reaches the database after the crash. A new worker under
// its ID finds the message sending, does not send it again, and finds it
// in Sent, so Gmail holds one copy.
func TestWorkerCrashDuringSend(t *testing.T) {
	t.Parallel()

	// Given a member's message whose send reached Gmail, its reply held.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	held := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/messages/send")
	message := sendMessage(t, api, member, account, "Crash")
	held.Accepted(t)

	// When the worker crashes, Gmail's reply arrives while the worker
	// shuts down, and a new worker starts under its ID.
	crashed := make(chan *failureRecorder, 1)
	go func() { crashed <- record(t, func(t testing.TB) { worker.Crash(t) }) }()
	require.Eventually(t, func() bool { return strings.Contains(worker.Logs(), `msg="shutting down HTTP server"`) }, 10*time.Second, 5*time.Millisecond)
	held.Release(t)
	crash := <-crashed
	require.False(t, crash.Failed(), crash.Messages())
	statusAfterCrash := messageStatus(t, api, member, message)
	deployment.StartCopy(t, workerOptions)
	deployment.WaitForJobs(t)

	// Then the message was left sending, is sent now, and Gmail's Sent
	// holds it once.
	assert.Equal(t, "sending", statusAfterCrash, "the send saved Gmail's answer after the crash")
	assert.Equal(t, "sent", messageStatus(t, api, member, message))
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), "amplop.sync.minutely")
	require.NoError(t, err)
	deployment.WaitForJobs(t)
	assert.Equal(t, []string{"Crash"}, conversationSubjects(t, api, member, "sent"))
}
