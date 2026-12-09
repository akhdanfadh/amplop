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

	"amplop/internal/identity/identityjobs"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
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

// A worker under a name another copy holds refuses to start, naming it,
// before any other step; a worker under another name starts. The name is
// free again once its holder has stopped.
func TestNameHeld(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	first := deployment.StartCopy(t, workerOptions)

	// A search index and a store that do not answer: a step before the
	// lock would fail on them instead.
	unreachable := map[string]string{"AMPLOP_MEILISEARCH_URL": "http://127.0.0.1:1", "AMPLOP_S3_ENDPOINT": "http://127.0.0.1:1"}
	second := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.Worker, Settings: unreachable})
	err := second.WaitExit(t)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker, Settings: map[string]string{"AMPLOP_WORKER_NAME": "other"}})
	first.Stop(t)
	deployment.StartCopy(t, workerOptions)

	require.ErrorIs(t, err, server.ErrNameHeld)
	require.ErrorContains(t, err, `a copy named "worker" already runs jobs on this database`)
}

// A worker whose stop left DBOS work running, here a Gmail send whose
// reply is held past DBOS's wait for it, keeps its name: the stop fails,
// and amplop refuses a new worker under the name while the send goes on.
func TestNameHeldAfterUnfinishedStop(t *testing.T) {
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
	// starts under its name.
	stopped := record(t, func(t testing.TB) { worker.Stop(t) })
	restarted := deployment.LaunchCopy(t, workerOptions)
	err := restarted.WaitExit(t)
	held.Release(t)

	// Then the stop fails, as DBOS left the send running, and amplop
	// refuses the new worker.
	assert.True(t, stopped.Failed(), "the stop passed with the send still running")
	assert.Contains(t, stopped.Messages(), dbosutil.ErrShutdownUnfinished.Error())
	assert.ErrorIs(t, err, server.ErrNameHeld)
}

// A worker whose name's lock session ends stops by itself with
// [server.ErrNameLost]: another copy may take the name from then on.
func TestNameLost(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	var ended int64
	err := deployment.DB.QueryRow(t.Context(), "SELECT count(*) FILTER (WHERE pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1", "amplop name-lock worker").Scan(&ended)
	require.NoError(t, err)
	require.Equal(t, int64(1), ended, "sessions of the worker's name lock ended")
	err = worker.WaitExit(t)

	require.ErrorIs(t, err, server.ErrNameLost)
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
	// A Date header has whole seconds (RFC 5322, section 3.3).
	assert.Equal(t, deployment.Clock.Now().Truncate(time.Second), date.UTC())
}

// The worker counts by the test's clock: the password reset attempts'
// cleanup, fired by the test while its schedule stays paused, deletes a
// reset request's attempt only once the clock has moved past the time
// attempts are kept.
func TestWorkerClock(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	askResetLink(t, deployment, api, "kate@example.org")
	deployment.WaitForJobs(t)
	cleanup := func() {
		_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), resetAttemptsCleanup)
		require.NoError(t, err)
		deployment.WaitForJobs(t)
	}

	cleanup()
	kept := attempts(t, deployment)
	deployment.Clock.Advance(25 * time.Hour)
	cleanup()

	assert.Equal(t, int64(1), kept, "the cleanup deleted a fresh attempt")
	assert.Equal(t, int64(0), attempts(t, deployment), "the cleanup kept an expired attempt")
	schedule, err := dbos.GetSchedule(deployment.Jobs(t), resetAttemptsCleanup)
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
	last := identityjobs.DefaultWaits().LinkRetries.Attempts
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
	assert.Equal(t, workerSchedules, crons)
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
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	deployment.WaitForJobs(t)
	assert.Equal(t, []string{"Crash"}, conversationSubjects(t, api, member, "sent"))
}
