package apitests

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
	"amplop/internal/server/servertest"
)

// copyRunsText is what a refusal tells the operator while a copy still uses a
// restored database.
const copyRunsText = "another copy of amplop is still using this database. Stop amplop on every machine, then try again"

// otherWorker starts a worker under another name than the kit's: a worker that
// never comes back must not keep its runs after a restore.
var otherWorker = servertest.CopyOptions{Role: servertest.Worker, Settings: map[string]string{"AMPLOP_WORKER_NAME": "other"}}

// recordRestore records with amplop record-restore that the deployment's
// database was restored.
func recordRestore(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.RecordRestore(t)
	require.NoError(t, err)
}

// runStatuses returns how many runs of workflow have each status.
func runStatuses(t *testing.T, deployment *servertest.Deployment, workflow string) map[dbos.WorkflowStatusType]int {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(workflow), dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	require.NoError(t, err)
	statuses := map[dbos.WorkflowStatusType]int{}
	for _, run := range runs {
		statuses[run.Status]++
	}
	return statuses
}

// No message goes out twice after a restore: one that was waiting at the backup
// ends unknown, for its sender to decide, and one that was being sent is found
// in Gmail's Sent and ends sent.
func TestRestoreMessages(t *testing.T) {
	t.Parallel()

	// Given a backup made with one message at Gmail, its answer lost, and one
	// waiting for a worker.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	held := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)
	sending := sendMessage(t, api, member, account, "Being sent")
	held.Accepted(t)
	crashWhileHeld(t, worker, held)
	waiting := sendMessage(t, api, member, account, "Waiting")
	require.Equal(t, "sending", messageStatus(t, api, member, sending))
	require.Equal(t, "waiting", messageStatus(t, api, member, waiting))
	restore := deployment.Backup(t)

	// And both reached Gmail after it.
	worker = deployment.StartCopy(t, workerOptions)
	deployment.WaitForJobs(t)
	require.Equal(t, "sent", messageStatus(t, api, member, waiting))
	worker.Stop(t)
	api.Stop(t)

	// When the backup is restored, and amplop starts again.
	restore(t)
	recordRestore(t, deployment)
	api = deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.StartCopy(t, otherWorker)
	deployment.WaitForJobs(t)

	// Then, once maintenance ended and the member signed in again, the messages
	// say how they ended, and Gmail holds each once.
	require.Equal(t, http.StatusUnauthorized, statusOf(t, member, api, "/api/v0/sessions/current"))
	keepPasswords(t, deployment)
	_, err := deployment.EndMaintenance(t)
	require.NoError(t, err)
	member, _ = signInAs(t, api, servertest.MemberEmail, "after the restore")
	assert.Equal(t, "sent", messageStatus(t, api, member, sending))
	unknown := readOutgoing(t, api, member, waiting)
	assert.Equal(t, "unknown", unknown.Status)
	assert.Contains(t, unknown.AllowedActions, "send-again")
	var subjects []string
	for _, message := range sentAt(t, gmailAs(t, deployment, "alex@example.com")) {
		subjects = append(subjects, message.Header.Get("Subject"))
	}
	assert.ElementsMatch(t, []string{"Being sent", "Waiting"}, subjects)
}

// statusOf returns the status api answers client's read of path with.
func statusOf(t *testing.T, client *http.Client, api *servertest.Copy, path string) int {
	t.Helper()
	resp, err := client.Get(api.URL.JoinPath(path).String())
	require.NoError(t, err)
	return readAnswer(t, resp).StatusCode
}

// After a restore no reset link that waited at the backup is mailed, whether a
// worker had taken its job or not, while the notice of a changed password still
// goes out.
func TestRestoreEmails(t *testing.T) {
	t.Parallel()

	// Given a backup made with a link's job that a worker had taken, another
	// that waited, and the notice of a reset the member completed.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	secret := sendResetLink(t, deployment, api, mailServer)
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
	askResetLink(t, deployment, api, servertest.MemberEmail)
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the link job did not wait for the member's row")
	worker.Crash(t)
	require.NoError(t, holder.Rollback(t.Context()))
	askResetLink(t, deployment, api, servertest.MemberEmail)
	status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	require.Equal(t, map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusSuccess: 1, dbos.WorkflowStatusPending: 1, dbos.WorkflowStatusEnqueued: 1}, runStatuses(t, deployment, resetLinkWorkflow))
	restore := deployment.Backup(t)
	api.Stop(t)
	sent := len(mailServer.Messages())

	// When it is restored, and a worker starts.
	restore(t)
	recordRestore(t, deployment)
	deployment.StartCopy(t, otherWorker)
	deployment.WaitForJobs(t, resetLinkWorkflow)

	// Then
	var subjects []string
	for _, message := range mailServer.Messages()[sent:] {
		subjects = append(subjects, messageSubject(t, message))
	}
	assert.Equal(t, []string{"Your amplop password was changed"}, subjects)
	assert.Equal(t, map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusSuccess: 1, dbos.WorkflowStatusCancelled: 2}, runStatuses(t, deployment, resetLinkWorkflow))
}

// A sync that ran at the backup is not resumed after a restore: the minute's
// schedule starts it again, and no second one beside it.
func TestRestoreSync(t *testing.T) {
	t.Parallel()

	// Given a backup made while a worker copied an account.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
	account := connectGmail(t, deployment, api, deployment.Member(t))
	held.Accepted(t)
	restore := deployment.Backup(t)
	crashWhileHeld(t, worker, held)
	api.Stop(t)

	// When it is restored, a worker starts, and the schedule runs twice while
	// the copy goes on.
	restore(t)
	recordRestore(t, deployment)
	deployment.StartCopy(t, otherWorker)
	held = deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
	for range 2 {
		run, err := dbos.TriggerSchedule[int](deployment.Jobs(t), syncSchedule)
		require.NoError(t, err)
		_, err = run.GetResult(dbos.WithHandleTimeout(10 * time.Second))
		require.NoError(t, err)
	}
	held.Accepted(t)
	held.Release(t)
	deployment.WaitForJobs(t, syncWorkflow)

	// Then
	assert.Equal(t, map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusCancelled: 1, dbos.WorkflowStatusSuccess: 1}, runStatuses(t, deployment, syncWorkflow))
	assert.Equal(t, 1, messageCount(t, deployment, account))
}

// Copies that start at once on a restored database prepare it once, before
// either is ready. The one that runs jobs holds the lock on its name by then,
// which is no sign of a copy that uses the database.
func TestRestoreAtStart(t *testing.T) {
	t.Parallel()

	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.Backup(t)(t)
	recordRestore(t, deployment)

	// When
	worker := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	api := deployment.LaunchCopy(t, servertest.CopyOptions{})

	// Then a start whose update finds the other copy running, which prepared
	// the database, has nothing left to refuse.
	worker.WaitReady(t)
	api.WaitReady(t)
	assert.Equal(t, 1, strings.Count(deployment.Logs(), `msg="prepared the restored database`))
	assert.Equal(t, 1, savedRows(t, deployment, "SELECT count(*) FROM audit_events WHERE action = 'database-restored'"))
	assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM recorded_restore"))
}

// amplop record-restore refuses while a copy in any role runs, and saves
// nothing. Once the copy stopped, it records the restore and says what follows.
func TestRecordRestore(t *testing.T) {
	t.Parallel()
	for name, role := range everyRole {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			running := deployment.StartCopy(t, servertest.CopyOptions{Role: role})

			// When
			refused, err := deployment.RecordRestore(t)

			// Then
			require.EqualError(t, err, "nothing was saved: "+copyRunsText)
			assert.Empty(t, refused)
			assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM recorded_restore"))

			// And
			running.Stop(t)
			writers := noteWriters(t, deployment, "recorded_restore")
			output, err := deployment.RecordRestore(t)
			require.NoError(t, err)
			assert.Equal(t, []string{"amplop record-restore"}, writers())
			var database string
			require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT current_database()").Scan(&database))
			assert.Equal(t, `Done. amplop now knows that the database "`+database+`" was restored.

Once you start amplop:
- Everyone has to sign in again.
- amplop is under maintenance: only administrators can sign in, until one of
  them ends it in the app or you run amplop end-maintenance.
- When maintenance ends, members' old passwords stop working: each chooses a
  new one through an emailed link, which needs a test message sent in the app
  first. After a planned move, an administrator can keep the old ones instead,
  in the app, on the page Restored from a backup.
- An administrator without two-factor authentication needs a new password
  before signing in: run amplop recover-admin <email>.
- Messages that were waiting to be sent when the backup was made will not
  go out. Their senders find them in the Outbox and can send them again.
- Once maintenance has ended, everyone whose account was in the backup gets a
  notice in amplop that says what to check.
- If system email has passed a test, amplop emails administrators about the
  restore as it starts, and everyone else who is active when maintenance ends.
`, output)
			var recorded time.Time
			require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT recorded_at FROM recorded_restore").Scan(&recorded))
			assert.WithinDuration(t, deployment.Clock.Now(), recorded, 0)
		})
	}
}

// amplop record-restore sees a copy before it uses the database: a copy that
// went on unseen would serve what the next start prepares.
func TestRecordRestoreDuringStart(t *testing.T) {
	t.Parallel()

	// Given a copy whose start waits to open the database.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	launchHeldAt(t, deployment, "amplop api")

	// When
	_, err := deployment.RecordRestore(t)

	// Then
	require.EqualError(t, err, "nothing was saved: "+copyRunsText)
}

// holdSignIn sends api a sign-in that waits for the member's row, and returns
// the transaction that holds the row, to let the sign-in go on.
func holdSignIn(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) pgx.Tx {
	t.Helper()
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
	sendAway(servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword))
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the sign-in did not wait for the member's row")
	return holder
}

// waitRequestOutlastsStop waits until a copy in the role api that stops has
// given up waiting for its requests: it then closes its job client, before the
// pool that a request still uses.
func waitRequestOutlastsStop(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	require.Eventually(t, func() bool {
		var closed bool
		err := deployment.DB.QueryRow(t.Context(),
			"SELECT count(*) = 0 FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'amplop api dbos client'").Scan(&closed)
		return assert.NoError(t, err) && closed
	}, shutdownWait, shutdownPoll, "the copy did not close its job client")
}

// A copy that stops keeps the copy lock until its last request has ended, also
// one that outlasts the stop's wait for requests: it could still write to a
// database restored meanwhile.
func TestCopyLockOutlastsRequests(t *testing.T) {
	t.Parallel()

	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	holder := holdSignIn(t, deployment, api)

	// When the copy stops, and someone records a restore while the sign-in
	// still runs.
	stopped := make(chan *failureRecorder, 1)
	go func() { stopped <- record(t, func(t testing.TB) { api.Stop(t) }) }()
	waitRequestOutlastsStop(t, deployment)
	_, err := deployment.RecordRestore(t)
	require.NoError(t, holder.Rollback(t.Context()))

	// Then the command is refused, and the stop says that a request outlasted
	// it.
	require.EqualError(t, err, "nothing was saved: "+copyRunsText)
	stop := postgrestest.Receive(t, stopped, "the copy did not stop")
	assert.Contains(t, stop.Messages(), context.DeadlineExceeded.Error())
}

// copyLockSessions selects the sessions that hold the copy lock, by their
// number and name.
const copyLockSessions = `SELECT pid, application_name FROM pg_locks JOIN pg_stat_activity USING (pid)
	WHERE locktype = 'advisory' AND objsubid = 1 AND datname = current_database()
		AND (classid::bigint << 32 | objid::bigint) = hashtextextended('amplop.copy', 0)`

// endCopyLock ends the session that holds the copy lock under name.
func endCopyLock(t *testing.T, deployment *servertest.Deployment, name string) {
	t.Helper()
	ended := savedRows(t, deployment, "SELECT count(*) FILTER (WHERE pg_terminate_backend(pid)) FROM ("+copyLockSessions+") held WHERE application_name = '"+name+"'")
	require.Equal(t, 1, ended)
}

// A copy in any role stops by itself with [server.ErrLockLost] once the copy
// lock is lost: a restore could begin without anyone seeing it. The lock's
// session shows under the copy's own name, by which the guide's list tells an
// operator which copy runs, and so does the error.
func TestCopyLockLost(t *testing.T) {
	t.Parallel()
	names := map[string]string{"all": "amplop all worker", "api": "amplop api", "worker": "amplop worker worker"}
	for name, role := range everyRole {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			running := deployment.StartCopy(t, servertest.CopyOptions{Role: role})

			// When
			endCopyLock(t, deployment, names[name])
			err := running.WaitExit(t)

			// Then
			require.ErrorIs(t, err, server.ErrLockLost)
			require.ErrorContains(t, err, `copy "`+names[name]+`": `)
		})
	}
}

// A copy that stops for its lost copy lock, and whose stop then fails too, says
// both: the failure alone would hide why the copy stopped.
func TestCopyLockLostBesideFailure(t *testing.T) {
	t.Parallel()

	t.Run("a request outlasts the stop, both are said", func(t *testing.T) {
		t.Parallel()
		// Given
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		holder := holdSignIn(t, deployment, api)

		// When
		endCopyLock(t, deployment, "amplop api")
		waitRequestOutlastsStop(t, deployment)
		require.NoError(t, holder.Rollback(t.Context()))
		err := api.WaitExit(t)

		// Then
		require.ErrorIs(t, err, server.ErrLockLost)
		require.ErrorIs(t, err, context.DeadlineExceeded)
	})

	t.Run("a job outlasts the stop, both are said", func(t *testing.T) {
		t.Parallel()
		// Given a worker whose send reached Gmail, its reply held.
		deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		member := deployment.Member(t)
		worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		account := connectGmail(t, deployment, api, member)
		deployment.WaitForJobs(t)
		held := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)
		sendMessage(t, api, member, account, "Held")
		held.Accepted(t)

		// When
		endCopyLock(t, deployment, "amplop worker worker")
		err := worker.WaitExit(t)
		held.Release(t)

		// Then
		require.ErrorIs(t, err, server.ErrLockLost)
		require.ErrorIs(t, err, dbosutil.ErrShutdownUnfinished)
	})
}

// A copy that cannot take the copy lock does not start: a restore would not see
// it.
func TestCopyLockRefused(t *testing.T) {
	t.Parallel()
	// Given a session that holds the lock alone, which nothing of amplop's
	// does.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	takeLocks(t, deployment, "SELECT pg_advisory_xact_lock(hashtextextended('amplop.copy', 0))")

	// When
	refused := deployment.LaunchCopy(t, servertest.CopyOptions{})

	// Then
	require.ErrorIs(t, refused.WaitExit(t), postgres.ErrLockHeld)
}
