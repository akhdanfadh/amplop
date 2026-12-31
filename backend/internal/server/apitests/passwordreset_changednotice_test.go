package apitests

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/identityjobs"
	"amplop/internal/infra/dbosutil/dbosutiltest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// resetBeforeNotice mails the member a reset link through a mail server
// that accepts it, moves system email to server, and completes the reset,
// which saves the notice's job. It returns how long the deployment's log
// was before the reset.
func resetBeforeNotice(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, server *noticeServer) int {
	t.Helper()
	secret := sendResetLink(t, deployment, api, useMailServer(t, api, deployment.Admin(t)))
	useNoticeServer(t, deployment, api, server)
	before := len(deployment.Logs())
	status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	return before
}

// The notice goes to the address the account has when the job runs, and
// names the change's time in UTC. An account deactivated or gone by then
// gets none. The log warns of a notice that could not be sent for any other
// reason.
func TestPasswordChangedNotice(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		change  string // SQL run with the account's ID before the job runs
		to      []string
		level   string
		outcome string
	}{
		{"address changed", "UPDATE users SET email = 'new@example.com' WHERE id = $1", []string{"new@example.com"}, "INFO", `outcome=sent`},
		{"account deactivated", "UPDATE users SET deactivated_at = now() WHERE id = $1", []string{}, "INFO", `outcome="skipped: the account is missing or deactivated"`},
		{"account deleted", "WITH events AS (DELETE FROM audit_events WHERE $1 IN (actor_user_id, target_user_id)) DELETE FROM users WHERE id = $1", []string{}, "INFO", `outcome="skipped: the account is missing or deactivated"`},
		{"address unusable", "UPDATE users SET email = 'member' WHERE id = $1", []string{}, "WARN", `outcome="failed: the address or the saved password is unusable"`},
		{"system email removed", "DELETE FROM system_email WHERE $1::bigint > 0", []string{}, "WARN", `outcome="skipped: system email is not configured"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a completed reset whose notice no worker has taken, and
			// what happened to the account or system email since.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			member := memberID(t, deployment, servertest.MemberEmail)
			secret := sendResetLink(t, deployment, api, mailServer)
			worker.Stop(t)
			changedAt := deployment.Clock.Now()
			status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			_, err := deployment.DB.Exec(t.Context(), c.change, member)
			require.NoError(t, err)
			deployment.Clock.Advance(time.Hour)

			// When a worker runs the job an hour later.
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			deployment.WaitForJobs(t)

			// Then the notice goes where the account now is, or nowhere.
			messages := mailServer.Messages()[1:]
			require.Equal(t, c.to, recipients(messages))
			for _, message := range messages {
				assert.Equal(t, "Your amplop password was changed", messageSubject(t, message))
				assert.Equal(t, "The password of your amplop account at "+servertest.PublicURL+" was changed on "+
					changedAt.Format("2 January 2006 at 15:04 UTC")+", using a password reset link sent to this email address.\r\n\r\n"+
					"If you did this, you don't need to do anything.\r\n\r\n"+
					"If you didn't, someone else may be able to read your email. Contact your amplop administrator.\r\n", messageText(t, message))
			}
			assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=%s msg="password changed notice" user_id=%d %s`, c.level, member, c.outcome))
		})
	}
}

// A notice the mail server refuses for now is sent again until it is
// taken, and each refused try is logged with the member.
func TestPasswordChangedNoticeRetried(t *testing.T) {
	t.Parallel()

	// Given a mail server that refuses the notice for now twice.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	server := &noticeServer{refuse: func(_ string, tries int) bool { return tries <= 2 }}

	// When the member completes a reset.
	resetBeforeNotice(t, deployment, api, server)
	deployment.WaitForJobs(t)

	// Then the third try sends the notice, and each refused try has its
	// line.
	attempt := "try " + servertest.MemberEmail
	assert.Equal(t, []string{attempt, attempt, attempt, "sent " + servertest.MemberEmail}, server.events())
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, changedNoticeWorkflow).Status)
	member := memberID(t, deployment, servertest.MemberEmail)
	refused := logLines(deployment.Logs(), `msg="password changed notice not sent; trying again later"`)
	require.Len(t, refused, 2)
	for _, line := range refused {
		assert.Contains(t, line, fmt.Sprintf("user_id=%d", member))
	}
	assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=INFO msg="password changed notice" user_id=%d outcome=sent`, member))
}

// A notice whose every send fails ends its job in error once its retries
// run out, readable in DBOS's tables, and the log names the member and where
// the send failed, with no line of a library's beside amplop's own. The mail
// server's reply, which can quote the message, is in system email's own
// line, and in neither the job's line nor its saved error.
func TestPasswordChangedNoticeGivesUp(t *testing.T) {
	t.Parallel()

	// Given a mail server that refuses the notice for now, with the reply
	// "try again later".
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	refusing := &noticeServer{refuse: func(string, int) bool { return true }}

	// When the member completes a reset.
	before := resetBeforeNotice(t, deployment, api, refusing)
	deployment.WaitForJobs(t, changedNoticeWorkflow)
	logs := deployment.Logs()[before:]

	// Then the run ended in error after its retries, saying where the send
	// failed.
	assert.Len(t, refusing.events(), identityjobs.DefaultWaits().NoticeRetries.Attempts+1)
	run := failedRun(t, deployment, changedNoticeWorkflow)
	steps, err := dbos.GetWorkflowSteps(deployment.Jobs(t), run.ID)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	require.EqualError(t, steps[0].Error, "password changed notice not sent: failed at recipient")
	assertPortableErrors(t, steps[0].Error, run.Error)
	failures := logLines(logs, `level=WARN msg="password changed notice failed"`)
	require.Len(t, failures, 1)
	assert.Contains(t, failures[0], fmt.Sprintf("user_id=%d", memberID(t, deployment, servertest.MemberEmail)))
	assert.Contains(t, failures[0], "failed at recipient")
	assert.NotContains(t, failures[0], "try again later")
	sends := logLines(logs, `msg="system email send failed" purpose="password changed notice"`)
	require.NotEmpty(t, sends)
	assert.Contains(t, sends[0], "try again later")
	assertOwnProblemLines(t, logs, "system email send failed", "password changed notice not sent; trying again later", "password changed notice failed")
}

// A notice whose sign-in the mail server refuses for good is tried as often
// as the job's retries say, and its job then ends in error: an
// administrator may fix the settings meanwhile.
func TestPasswordChangedNoticeSignInRefused(t *testing.T) {
	t.Parallel()

	// Given a member's reset link, and a mail server that has refused every
	// sign-in for good since.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	secret := sendResetLink(t, deployment, api, useMailServer(t, api, deployment.Admin(t)))
	refuseSignIn("535 5.7.8 Authentication credentials invalid")(t, deployment, api)

	// When the member completes a reset.
	status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	deployment.WaitForJobs(t, changedNoticeWorkflow)

	// Then the run ended in error at the sign-in, after every try.
	require.ErrorContains(t, failedRun(t, deployment, changedNoticeWorkflow).Error, "password changed notice not sent: failed at auth")
	assert.Len(t, logLines(deployment.Logs(), `msg="system email send failed" purpose="password changed notice"`),
		identityjobs.DefaultWaits().NoticeRetries.Attempts+1)
}

// A try that cannot read the account is a failed one, so a notice whose every
// try fails so ends its job in error, not in an outcome.
func TestPasswordChangedNoticeAccountUnreadable(t *testing.T) {
	t.Parallel()

	// Given a completed reset whose notice no worker has taken, and then the
	// account made unreadable by renaming a column the notice reads. A start
	// reads the users table too, but not that column.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	secret := sendResetLink(t, deployment, api, useMailServer(t, api, deployment.Admin(t)))
	worker.Stop(t)
	status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE users RENAME COLUMN deactivated_at TO deactivated_at_gone")
	require.NoError(t, err)

	// When a worker runs the job.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t, changedNoticeWorkflow)

	// Then the run ended in storage's error, after every try.
	assertNoticeUnread(t, deployment, "read password changed notice")
}

// A try that cannot read the email settings is a failed one too.
func TestPasswordChangedNoticeSettingsUnreadable(t *testing.T) {
	t.Parallel()

	// Given a member's reset link, and the email settings gone since. The
	// worker already runs, since a start reads them to check the keys.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	secret := sendResetLink(t, deployment, api, useMailServer(t, api, deployment.Admin(t)))
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE system_email RENAME TO gone")
	require.NoError(t, err)

	// When the member completes the reset.
	status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	deployment.WaitForJobs(t, changedNoticeWorkflow)

	// Then the run ended in storage's error, after every try.
	assertNoticeUnread(t, deployment, "read system email")
}

// assertNoticeUnread checks that the notice's job ended in an error holding
// want, after every try.
func assertNoticeUnread(t *testing.T, deployment *servertest.Deployment, want string) {
	t.Helper()
	require.ErrorContains(t, failedRun(t, deployment, changedNoticeWorkflow).Error, want)
	assert.Len(t, logLines(deployment.Logs(), `msg="password changed notice not sent; trying again later"`),
		identityjobs.DefaultWaits().NoticeRetries.Attempts)
}

// A worker stopped during a send leaves the notice to the next worker,
// which sends it. The stopped worker logs no failure, since a stop is no
// failure of the notice.
func TestPasswordChangedNoticeStopped(t *testing.T) {
	t.Parallel()

	// Given a worker whose first send of the notice the mail server holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	held := holdSend(t)
	mailServer := &noticeServer{refuse: func(_ string, tries int) bool {
		if tries > 1 {
			return false
		}
		held.wait()
		return true
	}}
	resetBeforeNotice(t, deployment, api, mailServer)
	postgrestest.Receive(t, held.arrived, "the notice was never sent")

	// When the worker stops while the send waits, and a new one starts. The
	// mail server lets go only once the stop is over, and also after a
	// failed one, which is why its failure is recorded here.
	stopped := record(t, func(t testing.TB) { worker.Stop(t) })
	held.release()
	require.False(t, stopped.Failed(), stopped.Messages())
	left := runStatus(t, deployment, changedNoticeWorkflow)
	require.Equal(t, dbos.WorkflowStatusPending, left.Status)
	steps, err := dbos.GetWorkflowSteps(deployment.Jobs(t), left.ID)
	require.NoError(t, err)
	require.Empty(t, steps, "the stop came after the step")
	next := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then the new worker sends the notice, and the stopped one logged no
	// failure.
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, changedNoticeWorkflow).Status)
	attempt := "try " + servertest.MemberEmail
	assert.Equal(t, []string{attempt, attempt, "sent " + servertest.MemberEmail}, mailServer.events())
	assert.Contains(t, next.Logs(), "outcome=sent")
	assert.NotContains(t, worker.Logs(), "password changed notice failed")
}

// A password changed notice an older build left behind ends on this build:
// one it only queued is sent, and one whose send it recorded ends without a
// second mail.
func TestPasswordChangedNoticeOlderBuild(t *testing.T) {
	t.Parallel()

	t.Run("queued", func(t *testing.T) {
		t.Parallel()

		// Given a notice job an older build queued and never took.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := useMailServer(t, api, deployment.Admin(t))
		requireMemberID(t, deployment, 2)
		dbosutiltest.LeaveOlderRun(t, api.Config.Database, dbosutiltest.OlderRun{
			Queue:    "amplop.email",
			Workflow: "amplop.password-changed-notice",
			Input:    map[string]any{"UserID": 2, "ChangedAt": "2026-01-02T15:04:05.123456Z"},
			Portable: true,
		})

		// When this build's worker starts.
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		// A run still unfinished here means this build's worker did not take
		// or end it: the queue's name, the workflow's name or the application
		// version no longer matches what the older build saved.
		deployment.WaitForJobs(t)

		// Then the member gets the notice, naming the input's time.
		assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, "amplop.password-changed-notice").Status)
		require.Len(t, mailServer.Messages(), 1, "no notice was mailed: the saved input's UserID no longer reads back")
		assert.Equal(t, servertest.MemberEmail, mailServer.Messages()[0].To, "the notice went to another account than the saved input names")
		assert.Contains(t, messageText(t, mailServer.Messages()[0]), "was changed on 2 January 2026 at 15:04 UTC",
			"the saved input's ChangedAt no longer reads back")
		assert.Contains(t, deployment.Logs(), `level=INFO msg="password changed notice" user_id=2 outcome=sent`,
			"the job's line does not hold the saved input's ID and a sent outcome")
	})

	// A row for each outcome the job returns that is no failure, as its step
	// records it. An older build recorded another text for a missing or
	// deactivated account; a run it left with that text ends the same way, but
	// logs a warning, as Outcome.Failed does not know the text.
	for _, c := range []struct{ name, result, outcome string }{
		{"step recorded: sent", "sent", `outcome=sent`},
		{"step recorded: no recipient", "skipped: the account is missing or deactivated", `outcome="skipped: the account is missing or deactivated"`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a notice job whose send an older build ran and recorded,
			// stopped before the run ended.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			dbosutiltest.LeaveOlderRun(t, api.Config.Database, dbosutiltest.OlderRun{
				Queue:    "amplop.email",
				Workflow: "amplop.password-changed-notice",
				Input:    map[string]any{"UserID": 2, "ChangedAt": "2026-01-02T15:04:05.123456Z"},
				Worker:   "worker",
				Steps:    []dbosutiltest.OlderStep{{Name: "send notice", Result: c.result}},
				Portable: true,
			})

			// When this build's worker starts.
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			// A run still unfinished here means what it does for a queued one.
			deployment.WaitForJobs(t)

			// Then the run ends in success, mails nothing, and logs the
			// input's ID and the recorded outcome.
			assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, "amplop.password-changed-notice").Status,
				"this build cannot end the run: the step's name or its result's form changed")
			assert.Empty(t, mailServer.Messages(), "a recorded send was sent again")
			assert.Contains(t, deployment.Logs(), `level=INFO msg="password changed notice" user_id=2 `+c.outcome,
				"the job's line does not hold the saved input's ID, or the recorded outcome no longer reads as this build's")
		})
	}
}
