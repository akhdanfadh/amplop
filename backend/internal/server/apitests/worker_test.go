package apitests

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
	"amplop/internal/server/servertest"
)

// requireNoWorkerSessions requires that the worker copy named name, which has
// stopped, holds no session on the test's database, from any of its pools:
// amplop's own, named "amplop worker" and the name, and its DBOS client's and
// DBOS worker's, named the same and a suffix. It waits for the last ones to
// go: a pool closes a connection without waiting for PostgreSQL to end its
// session, which is listed until then.
func requireNoWorkerSessions(t *testing.T, deployment *servertest.Deployment, name string) {
	t.Helper()
	const query = `
SELECT count(*) FROM pg_stat_activity
WHERE datname = current_database()
  AND (application_name = $1 OR starts_with(application_name, $1 || ' '))`
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		var sessions int
		require.NoError(collect, deployment.DB.QueryRow(t.Context(), query, "amplop worker "+name).Scan(&sessions))
		assert.Zero(collect, sessions)
	}, time.Minute, 5*time.Millisecond, "the stopped worker still holds sessions")
}

// noFolder is a path no copy can make its content folder at: a file is on
// the way.
const noFolder = os.DevNull + "/content"

// A copy that runs jobs, in the role worker or all, under a name another
// copy holds refuses to start, naming it, before it updates the database or
// takes any later step, and never is ready; a copy under another name
// starts. The name is free again once its holder has stopped.
func TestNameHeld(t *testing.T) {
	t.Parallel()
	for label, role := range map[string]servertest.Role{"worker": servertest.Worker, "all": servertest.All} {
		t.Run(label, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			options := servertest.CopyOptions{Role: role}
			first := deployment.StartCopy(t, options)

			// A content folder that can't be made, so opening it before the
			// lock would fail the copy with another error. Sending the search
			// settings fails no start, so a stand-in for the search index
			// counts what reaches it instead.
			var searchRequests atomic.Int64
			search := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				searchRequests.Add(1)
				http.NotFound(w, r)
			}))
			t.Cleanup(search.Close)
			settings := map[string]string{"AMPLOP_MEILISEARCH_URL": search.URL, "AMPLOP_CONTENT_FOLDER": noFolder}
			second := deployment.LaunchCopy(t, servertest.CopyOptions{Role: role, Settings: settings})
			err := second.WaitExit(t)
			deployment.StartCopy(t, servertest.CopyOptions{Role: role, Settings: map[string]string{"AMPLOP_WORKER_NAME": "other"}})
			first.Stop(t)
			deployment.StartCopy(t, options)

			require.ErrorIs(t, err, server.ErrNameHeld)
			require.ErrorContains(t, err, `a copy named "worker" already runs jobs on this database`)
			assert.NotContains(t, second.Logs(), `msg="amplop is ready"`)
			assert.NotContains(t, second.Logs(), `msg="updating the database"`)
			assert.Zero(t, searchRequests.Load(), "the refused copy asked the search index")
		})
	}
}

// A copy that stopped keeps no connection to the search server, which allows
// only so many: a process can run several copies, as these tests do.
func TestStopClosesSearchConnections(t *testing.T) {
	t.Parallel()
	// Given a search server with no indexes, which counts its open
	// connections, and a copy that has sent it the search settings.
	var opened, open atomic.Int64
	search := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"results":[],"offset":0,"limit":100,"total":0}`)
	}))
	search.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			opened.Add(1)
			open.Add(1)
		case http.StateClosed:
			open.Add(-1)
		}
	}
	search.Start()
	t.Cleanup(search.Close)
	deployment := servertest.NewDeployment(t, servertest.Options{})
	started := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All, Settings: map[string]string{"AMPLOP_MEILISEARCH_URL": search.URL}})
	require.Eventually(t, func() bool { return strings.Contains(started.Logs(), `msg="search settings applied"`) },
		time.Minute, 5*time.Millisecond, "the copy did not send the search settings")
	require.Positive(t, opened.Load())

	// When
	started.Stop(t)

	// Then
	require.Eventually(t, func() bool { return open.Load() == 0 }, 10*time.Second, time.Millisecond, "the stopped copy still holds a connection")
}

// everyRole holds each role a copy can run, by amplop's name for it.
var everyRole = map[string]servertest.Role{"all": servertest.All, "api": servertest.API, "worker": servertest.Worker}

// A copy in any role that can't make its content folder stops at its start,
// before it is ready, with an error that names the setting.
func TestContentFolderRefused(t *testing.T) {
	t.Parallel()
	// Given a deployment.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	for name, role := range everyRole {
		t.Run(name, func(t *testing.T) {
			// When a copy starts on a path where no folder can be made.
			refused := deployment.LaunchCopy(t, servertest.CopyOptions{Role: role, Settings: map[string]string{"AMPLOP_CONTENT_FOLDER": noFolder}})
			err := refused.WaitExit(t)

			// Then it stops, naming the setting.
			require.ErrorContains(t, err, "AMPLOP_CONTENT_FOLDER: ")
			assert.NotContains(t, refused.Logs(), `msg="amplop is ready"`)
		})
	}
}

// A copy that closes a content folder other users could enter says so in its
// log.
func TestContentFolderClosed(t *testing.T) {
	t.Parallel()
	// Given a content folder that every user can enter, e.g. after a restore
	// that kept no modes.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	dir := t.TempDir()
	require.NoError(t, os.MkdirAll(filepath.Join(dir, syncedFolder), 0o700))
	own := filepath.Join(dir, filepath.Dir(syncedFolder))
	require.NoError(t, os.Chmod(own, 0o755))

	// When a copy starts on it.
	closed := deployment.StartCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_CONTENT_FOLDER": dir}})

	// Then its log says once that it closed the folder.
	assert.Equal(t, 1, strings.Count(closed.Logs(), `level=WARN msg="content folder was open to other users; closed it" folder=`+own))
}

// A copy whose content folder is empty stops when it can't ask the database
// whether content is missing, here for want of the table.
func TestContentMissingUnknown(t *testing.T) {
	t.Parallel()
	// Given a database without the table that names content.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	_, err := deployment.DB.Exec(t.Context(), "DROP TABLE message_parts CASCADE")
	require.NoError(t, err)

	// When a copy starts.
	err = deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.API}).WaitExit(t)

	// Then it stops, saying at which step.
	require.ErrorContains(t, err, "check for missing message content: ")
}

// API copies start while the search index is down, send no search settings,
// and save jobs but run none: two API copies each save a reset link's job,
// which waits until a worker copy starts, then runs under the worker's
// name, each link sending one message.
func TestRolesApart(t *testing.T) {
	t.Parallel()

	// Given two API copies whose search index does not answer, system email
	// on a mail server of the test's own, and a reset link for the member
	// asked through each.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	apiOptions := servertest.CopyOptions{Settings: map[string]string{"AMPLOP_MEILISEARCH_URL": "http://127.0.0.1:1"}}
	first := deployment.StartCopy(t, apiOptions)
	second := deployment.StartCopy(t, apiOptions)
	mailServer := useMailServer(t, first, deployment.Admin(t))
	askResetLink(t, deployment, first, servertest.MemberEmail)
	askResetLink(t, deployment, second, servertest.MemberEmail)
	statuses := func() []dbos.WorkflowStatusType {
		runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(resetLinkWorkflow))
		require.NoError(t, err)
		var statuses []dbos.WorkflowStatusType
		for _, run := range runs {
			statuses = append(statuses, run.Status)
			if run.Status == dbos.WorkflowStatusSuccess {
				assert.Equal(t, "worker", run.ExecutorID)
			}
		}
		return statuses
	}
	waiting := statuses()

	// When a worker copy starts.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then both jobs, which waited, ran under its name, and each link sent
	// one message.
	enqueued := []dbos.WorkflowStatusType{dbos.WorkflowStatusEnqueued, dbos.WorkflowStatusEnqueued}
	assert.Equal(t, enqueued, waiting)
	assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusSuccess, dbos.WorkflowStatusSuccess}, statuses())
	var recipients []string
	for _, message := range mailServer.Messages() {
		recipients = append(recipients, message.To)
	}
	assert.Equal(t, []string{servertest.MemberEmail, servertest.MemberEmail}, recipients)
	// A sent attempt would fail at once on the unreachable index and log.
	for _, api := range []*servertest.Copy{first, second} {
		assert.NotContains(t, api.Logs(), "search settings")
	}
}

// A worker copy answers its two health checks as any copy does, and 404 on
// every other path: the API's, its docs, its OpenAPI documents, and the web
// app's.
func TestWorkerAnswers(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	// A plain client: the spec check of the deployment's would refuse the
	// docs' 404, which the spec does not list.
	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)
	paths := []string{"/api/v0/health", "/api/v0/ready", "/", "/api/v0/setup", "/api/v0/docs", "/api/v0/openapi.json", "/api/v0/openapi.yaml",
		"/api/v0/openapi-3.0.json", "/api/v0/openapi-3.0.yaml", "/api/v0/unknown"}

	statuses := map[string]int{}
	bodies := map[string]string{}
	for _, path := range paths {
		resp, err := client.Get(worker.URL.JoinPath(path).String())
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, resp.Body.Close())
		require.NoError(t, err)
		statuses[path] = resp.StatusCode
		bodies[path] = string(body)
	}

	assert.Equal(t, map[string]int{
		"/api/v0/health":           http.StatusOK,
		"/api/v0/ready":            http.StatusOK,
		"/":                        http.StatusNotFound,
		"/api/v0/setup":            http.StatusNotFound,
		"/api/v0/docs":             http.StatusNotFound,
		"/api/v0/openapi.json":     http.StatusNotFound,
		"/api/v0/openapi.yaml":     http.StatusNotFound,
		"/api/v0/openapi-3.0.json": http.StatusNotFound,
		"/api/v0/openapi-3.0.yaml": http.StatusNotFound,
		"/api/v0/unknown":          http.StatusNotFound,
	}, statuses)
	assert.JSONEq(t, `{"data":{"status":"ok"}}`, bodies["/api/v0/health"])
	assert.JSONEq(t, `{"data":{"status":"ready"}}`, bodies["/api/v0/ready"])
}

// A worker whose stop left DBOS work running, here a Gmail send whose
// reply is held past DBOS's wait for it, keeps its name and the copy lock: the
// stop fails, and amplop refuses a new worker under the name, and to record a
// restore, while the send goes on.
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
	api.Stop(t)
	_, errRestore := deployment.RecordRestore(t)
	held.Release(t)

	// Then the stop fails, as DBOS left the send running, and amplop
	// refuses the new worker and the restore.
	assert.True(t, stopped.Failed(), "the stop passed with the send still running")
	assert.Contains(t, stopped.Messages(), dbosutil.ErrShutdownUnfinished.Error())
	require.ErrorIs(t, err, server.ErrNameHeld)
	require.EqualError(t, errRestore, "nothing was saved: "+copyRunsText)
}

// loseName ends the database session that holds the lock on the worker name
// name, so its copy loses the name.
func loseName(t *testing.T, deployment *servertest.Deployment, name string) {
	t.Helper()
	var ended int64
	err := deployment.DB.QueryRow(t.Context(), "SELECT count(*) FILTER (WHERE pg_terminate_backend(pid)) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1", "amplop name-lock "+name).Scan(&ended)
	require.NoError(t, err)
	require.Equal(t, int64(1), ended, "sessions of the name's lock ended")
}

// A worker whose name's lock session ends stops by itself with
// [server.ErrLockLost]: another copy may take the name from then on.
func TestNameLost(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	loseName(t, deployment, "worker")
	err := worker.WaitExit(t)

	require.ErrorIs(t, err, server.ErrLockLost)
}

// A worker runs the jobs a request saved, and once stopped, its run having
// returned nil, none of its pools holds a connection to the database.
func TestWorkerStop(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	askResetLink(t, deployment, api, "kate@example.org")
	deployment.WaitForJobs(t)
	require.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)

	worker.Stop(t)

	requireNoWorkerSessions(t, deployment, "worker")
}

// A crashed worker leaves the job it was running unfinished; a new worker
// under its name resumes the job and ends it, dating the link's message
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
	// under the name.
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

// A worker saves each schedule, by its name and cron, read in UTC, and
// every one stays paused, so none fires during a test on its own, also
// once a second worker starts on the saved schedules.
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
		assert.Equal(t, "UTC", schedule.CronTimezone, schedule.ScheduleName)
	}
	assert.Equal(t, workerSchedules, crons)
}

// A worker that crashes while Gmail takes a message, its reply on the way,
// leaves the message sending: unlike a stop, which lets the send save its
// answer, nothing reaches the database after the crash. A new worker under
// its name finds the message sending, does not send it again, and finds it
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
	// shuts down, and a new worker starts under its name.
	crashWhileHeld(t, worker, held)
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
