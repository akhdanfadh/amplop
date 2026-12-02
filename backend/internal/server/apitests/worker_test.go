package apitests

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	amplopdbos "amplop/internal/dbos"
	"amplop/internal/postgrestest"
	"amplop/internal/servertest"
	"amplop/internal/smtptest"
	"amplop/internal/systememail"
)

// workerSessions counts the sessions of amplop's own pool of the worker
// with id on the test's database.
func workerSessions(t *testing.T, app *servertest.App, id string) int64 {
	t.Helper()
	var n int64
	err := app.DB.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1", "amplop worker "+id).Scan(&n)
	require.NoError(t, err)
	return n
}

// An app refuses a second worker, which would run under the first one's ID.
func TestStartWorkerOnce(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{})
	app.StartWorker(t)

	second := record(t, func(t testing.TB) { app.StartWorker(t) })

	assert.True(t, second.Failed(), "a second worker started")
	assert.Contains(t, second.Messages(), "the app already has a worker")
}

// A worker runs the jobs a request saved, and once stopped, its run having
// returned nil, amplop's own pool, named "amplop worker worker", holds no
// connection to the database. DBOS's pools are named "amplop" for serve
// and the worker alike, so they cannot be told apart.
func TestWorkerStop(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{})
	worker := app.StartWorker(t)
	askResetLink(t, app, "kate@example.org")
	app.WaitForJobs(t)
	require.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, app, resetLinkWorkflow).Status)

	worker.Stop(t)

	assert.Equal(t, int64(0), workerSessions(t, app, "worker"))
}

// A crashed worker leaves the job it was running unfinished; the worker
// restarted under its id resumes the job and ends it.
func TestWorkerCrashAndRestart(t *testing.T) {
	t.Parallel()

	// Given system email on a mail server of the test's own, and the
	// member's reset link job blocked by the member's row, which the test
	// holds.
	app := servertest.Start(t, servertest.Options{})
	mail := &smtptest.Server{Security: systememail.SecurityNone}
	settings := mail.Start(t)
	body := `{"host":"127.0.0.1","port":` + strconv.Itoa(settings.Port) + `,"security":"none","fromAddress":"amplop@example.com","fromName":"amplop"}`
	resp := put(t, app.Admin(t), app.URL.JoinPath("/api/v0/system-email").String(), body)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	askResetLink(t, app, servertest.MemberEmail)
	holder, err := app.DB.Begin(t.Context())
	require.NoError(t, err)
	// Ends the lock if the test stops before the rollback below; after it,
	// this one only reports a closed transaction.
	t.Cleanup(func() { holder.Rollback(context.Background()) }) //nolint:errcheck // Its error only says the transaction already ended.
	_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
	require.NoError(t, err)
	worker := app.StartWorker(t)
	postgrestest.WaitForLockBy(t, app.DB, "amplop worker worker", "the link job did not wait for the member's row")

	// When the worker crashes, the row is let go, and the worker restarts.
	worker.Crash(t)
	require.Equal(t, dbos.WorkflowStatusPending, runStatus(t, app, resetLinkWorkflow).Status)
	require.NoError(t, holder.Rollback(t.Context()))
	worker.Restart(t)

	// Then the restarted worker sends the link.
	app.WaitForJobs(t)
	run := runStatus(t, app, resetLinkWorkflow)
	assert.Equal(t, dbos.WorkflowStatusSuccess, run.Status)
	assert.Equal(t, "worker", run.ExecutorID)
	require.Len(t, mail.Messages(), 1)
	assert.Equal(t, servertest.MemberEmail, mail.Messages()[0].To)
}

// The worker counts by the test's clock: the hourly cleanup, fired by the
// test while its schedule stays paused, deletes a reset request's attempt
// only once the clock has moved past the time attempts are kept.
func TestWorkerClock(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{})
	app.StartWorker(t)
	askResetLink(t, app, "kate@example.org")
	app.WaitForJobs(t)
	cleanup := func() {
		_, err := dbos.TriggerSchedule[any](app.Jobs(t), scheduleOf(t, "amplop.cleanup"))
		require.NoError(t, err)
		app.WaitForJobs(t)
	}

	cleanup()
	kept := attempts(t, app)
	app.Clock.Advance(25 * time.Hour)
	cleanup()

	assert.Equal(t, int64(1), kept, "the cleanup deleted a fresh attempt")
	assert.Equal(t, int64(0), attempts(t, app), "the cleanup kept an expired attempt")
	schedule, err := dbos.GetSchedule(app.Jobs(t), scheduleOf(t, "amplop.cleanup"))
	require.NoError(t, err)
	assert.Equal(t, dbos.ScheduleStatusPaused, schedule.Status)
}

// attempts counts the saved password reset attempts.
func attempts(t *testing.T, app *servertest.App) int64 {
	t.Helper()
	var n int64
	require.NoError(t, app.DB.QueryRow(t.Context(), "SELECT count(*) FROM password_reset_attempts").Scan(&n))
	return n
}

// The worker waits and retries as the kit's jobs say, in milliseconds: a
// reset link whose mail server does not answer, as the template's does
// not, is retried until the account's link limit stops it, within the
// wait for jobs.
func TestWorkerJobs(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{})
	app.StartWorker(t)
	askResetLink(t, app, servertest.MemberEmail)

	app.WaitForJobs(t)

	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, app, resetLinkWorkflow).Status)
	// The kit keeps amplop's number of attempts; DBOS logs each retry.
	last := amplopdbos.DefaultJobs().LinkRetries.Attempts
	assert.Contains(t, app.Logs(), fmt.Sprintf(`step_name="send link" retry=%d`, last))
}

// Every schedule a worker saves stays paused, so none fires during a test
// on its own.
func TestSchedulesPaused(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{Gmail: &googleSeed})
	worker := app.StartWorker(t)
	worker.Stop(t)
	worker.Restart(t)

	schedules, err := dbos.ListSchedules(app.Jobs(t))
	require.NoError(t, err)

	assert.Len(t, schedules, len(amplopdbos.Schedules()))
	for _, schedule := range schedules {
		assert.Equal(t, dbos.ScheduleStatusPaused, schedule.Status, schedule.ScheduleName)
	}
}

// A worker that crashes while Gmail takes a message, its reply on the way,
// leaves the message sending: unlike a stop, which lets the send save its
// answer, nothing reaches the database after the crash. Restarted, the
// worker finds the message sending, does not send it again, and finds it in
// Sent, so Gmail holds one copy.
func TestWorkerCrashDuringSend(t *testing.T) {
	t.Parallel()

	// Given a member's message whose send reached Gmail, its reply held.
	app := servertest.Start(t, servertest.Options{Gmail: &googleSeed})
	member := app.Member(t)
	worker := app.StartWorker(t)
	account := connectGmail(t, app, member)
	app.WaitForJobs(t)
	held := app.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/messages/send")
	request, err := http.NewRequest(http.MethodPost, app.URL.JoinPath("/api/v0/outgoing-messages").String(), strings.NewReader(
		`{"connectedAccountId":`+strconv.FormatInt(account, 10)+`,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Crash","body":"Hi Blair"}`))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", uuid.New().String())
	var message struct{ Data struct{ ID uuid.UUID } }
	resp, err := member.Do(request)
	require.NoError(t, err)
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&message))
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	held.Accepted(t)

	// When the worker crashes, Gmail's reply arrives while the worker
	// shuts down, and the worker restarts.
	crashed := make(chan *failureRecorder, 1)
	go func() { crashed <- record(t, func(t testing.TB) { worker.Crash(t) }) }()
	require.Eventually(t, func() bool { return strings.Contains(app.Logs(), `msg="shutting down HTTP server"`) }, 10*time.Second, 5*time.Millisecond)
	held.Release(t)
	crash := <-crashed
	require.False(t, crash.Failed(), crash.Messages())
	statusAfterCrash := messageStatus(t, app, member, message.Data.ID)
	worker.Restart(t)
	app.WaitForJobs(t)

	// Then the message was left sending, is sent now, and Gmail's Sent
	// holds it once.
	assert.Equal(t, "sending", statusAfterCrash, "the send saved Gmail's answer after the crash")
	assert.Equal(t, "sent", messageStatus(t, app, member, message.Data.ID))
	_, err = dbos.TriggerSchedule[any](app.Jobs(t), scheduleOf(t, "amplop.sync-schedule"))
	require.NoError(t, err)
	app.WaitForJobs(t)
	assert.Equal(t, []string{"Crash"}, conversationSubjects(t, app, member, "sent"))
}
