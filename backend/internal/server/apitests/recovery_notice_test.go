package apitests

import (
	"fmt"
	"net/http"
	"net/textproto"
	"strings"
	"sync"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/dbosutil/dbosutiltest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// The addresses of the administrators these tests insert next to the
// template's.
const (
	secondAdminEmail = "second@example.com"
	thirdAdminEmail  = "third@example.com"
)

// A notice refused with a temporary reply is sent again and arrives. The
// next administrators are read when their own sends start, not when the
// list was made, so one deactivated or deleted in between gets nothing.
func TestRecoveryNoticeRetried(t *testing.T) {
	t.Parallel()

	// Given two more administrators, and a mail server that holds the
	// recovered administrator's first message until the test lets it go,
	// then refuses it for now.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	recoveredID := adminID(t, deployment)
	secondID := insertUser(t, deployment, secondAdminEmail, "admin")
	thirdID := insertUser(t, deployment, thirdAdminEmail, "admin")
	held := holdSend(t)
	mailServer := &noticeServer{}
	mailServer.refuse = func(to string, tries int) bool {
		if to != servertest.AdminEmail || tries > 1 {
			return false
		}
		held.wait()
		return true
	}
	useNoticeServer(t, deployment, api, mailServer)

	// When the operator recovers the template administrator, and while the
	// first message waits, the second administrator is deactivated and the
	// third deleted.
	_, err := deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")
	require.NoError(t, err)
	postgrestest.Receive(t, held.arrived, "the notice was never sent")
	_, err = deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE id = $2", deployment.Clock.Now(), secondID)
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), "DELETE FROM users WHERE id = $1", thirdID)
	require.NoError(t, err)
	held.release()

	// Then the notice arrives on its second try, and the other two
	// administrators get nothing: the deleted one is skipped too, not
	// retried as a failed read.
	deployment.WaitForJobs(t)
	assert.Equal(t, []string{"try " + servertest.AdminEmail, "try " + servertest.AdminEmail, "sent " + servertest.AdminEmail}, mailServer.events())
	assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=WARN msg="recovery notice not sent; trying again later" recovered_id=%d user_id=%d try=1 tries=%d `,
		recoveredID, recoveredID, identityjobs.DefaultWaits().NoticeRetries.Attempts+1), "the refused try has no line of amplop's")
	assert.Contains(t, deployment.Logs(), fmt.Sprintf(`msg="recovery notice" recovered_id=%d user_id=%d outcome=sent`, recoveredID, recoveredID))
	for _, skipped := range []int64{secondID, thirdID} {
		assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=INFO msg="recovery notice" recovered_id=%d user_id=%d outcome="skipped: the account is missing or deactivated"`, recoveredID, skipped))
	}
}

// A notice the mail server keeps refusing for now gives up after its
// retries, and the other administrators are still alerted after it, but
// the run ends in error.
func TestRecoveryNoticeGivesUp(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	insertUser(t, deployment, secondAdminEmail, "admin")
	// The recovered administrator is refused every time, the alert's
	// recipient only once.
	mailServer := &noticeServer{refuse: func(to string, tries int) bool { return to == servertest.AdminEmail || tries == 1 }}
	useNoticeServer(t, deployment, api, mailServer)
	before := len(deployment.Logs())

	_, err := deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")

	require.NoError(t, err)
	deployment.WaitForJobs(t, recoveryNoticeWorkflow)
	logs := deployment.Logs()[before:]
	run := failedRun(t, deployment, recoveryNoticeWorkflow)
	events := mailServer.events()
	alert := []string{"try " + secondAdminEmail, "try " + secondAdminEmail, "sent " + secondAdminEmail}
	require.Greater(t, len(events), len(alert)+1, "the notice was retried: %v", events)
	notice := events[:len(events)-len(alert)]
	assert.Equal(t, alert, events[len(notice):], "the alert arrives after the notice gave up")
	for _, event := range notice {
		assert.Equal(t, "try "+servertest.AdminEmail, event)
	}

	// The failed step and the run keep the reason.
	steps, err := dbos.GetWorkflowSteps(deployment.Jobs(t), run.ID)
	require.NoError(t, err)
	require.Len(t, steps, 3, "the list and two sends")
	require.EqualError(t, steps[1].Error, "recovery notice not sent: failed at recipient")
	assertPortableErrors(t, steps[1].Error, run.Error)

	// Each refused send is logged with its purpose, the own notice's or the
	// alert's, and the server's reply, which a notice need not hide, and
	// the give-up as a warning.
	recoveredID := adminID(t, deployment)
	assert.Contains(t, logs, `msg="system email send failed" purpose="recovery notice"`)
	assert.Contains(t, logs, `msg="system email send failed" purpose="recovery alert"`)
	assert.Contains(t, logs, `err="SMTP error 451: try again later"`)
	assert.Contains(t, logs, fmt.Sprintf(`level=WARN msg="recovery notice failed" recovered_id=%d user_id=%d`, recoveredID, recoveredID))
	assertOwnProblemLines(t, logs, "system email send failed", "recovery notice not sent; trying again later", "recovery notice failed", "recovery notice")
}

// A worker stopped during a send leaves the notice to the next worker,
// which sends it, and the run succeeds; the stopped worker logs no
// failure, since a stop is no failure of the notice.
func TestRecoveryNoticeStopped(t *testing.T) {
	t.Parallel()

	// Given a worker whose first send of the notice the mail server holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	held := holdSend(t)
	mailServer := &noticeServer{}
	mailServer.refuse = func(_ string, tries int) bool {
		if tries > 1 {
			return false
		}
		held.wait()
		return true
	}
	useNoticeServer(t, deployment, api, mailServer)
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	_, err := deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")
	require.NoError(t, err)
	postgrestest.Receive(t, held.arrived, "the notice was never sent")

	// When the worker stops while the send waits, and only then does the
	// mail server answer, and a new worker starts.
	// A failed stop must still let the mail server go, before the
	// cleanups close it, so the stop's failure is only recorded here.
	stopped := record(t, func(t testing.TB) { worker.Stop(t) })
	held.release()
	require.False(t, stopped.Failed(), stopped.Messages())
	next := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	// Then the new worker sends the notice, and the stopped one logged no
	// failure.
	deployment.WaitForJobs(t)
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, recoveryNoticeWorkflow).Status)
	assert.Contains(t, mailServer.events(), "sent "+servertest.AdminEmail)
	assert.Contains(t, next.Logs(), "outcome=sent")
	assert.NotContains(t, worker.Logs(), "recovery notice failed")
}

// A worker stopped while it lists the administrators leaves the run to the
// next worker too, and logs no failure.
func TestRecoveryNoticeStoppedListing(t *testing.T) {
	t.Parallel()

	// Given a running worker, since a start reads the users table too.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	mailServer := &noticeServer{refuse: func(string, int) bool { return false }}
	useNoticeServer(t, deployment, api, mailServer)
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	// And a recovery held at its audit event, with a lock on the users table
	// that waits for it. PostgreSQL then gives the table to that lock before
	// the worker can see the notice, so the worker's list waits.
	recovery := takeLocks(t, deployment, "LOCK TABLE audit_events IN ACCESS EXCLUSIVE MODE")
	recovered := postgrestest.Blocked(t, deployment.DB, func() error {
		_, err := deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")
		return err
	}, "the recovery did not wait at its audit event")
	holder := takeLocks(t, deployment, "SELECT 1")
	locked := postgrestest.Blocked(t, deployment.DB, func() error {
		_, err := holder.Exec(t.Context(), "LOCK TABLE users IN ACCESS EXCLUSIVE MODE")
		return err
	}, "the lock did not wait for the recovery")
	require.NoError(t, recovery.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, locked))
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the list did not wait for the users table")

	// When the worker stops while its list waits, and a new worker starts
	// once the table is free.
	worker.Stop(t)
	require.NoError(t, holder.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, recovered))
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	// Then the new worker sends the notice, and the stopped one logged no
	// failure.
	deployment.WaitForJobs(t)
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, recoveryNoticeWorkflow).Status)
	assert.Contains(t, mailServer.events(), "sent "+servertest.AdminEmail)
	assert.NotContains(t, worker.Logs(), "recovery notice failed")
}

// A list of administrators that cannot be read is retried until its
// retries are spent, and the run then ends in error with the failure
// logged.
func TestRecoveryNoticeListGivesUp(t *testing.T) {
	t.Parallel()

	// Given a recovery saved while no worker runs, and then the
	// administrators' list made unreadable by renaming a column it reads.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	recoveredID := adminID(t, deployment)
	_, err := deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), "ALTER TABLE users RENAME COLUMN deactivated_at TO deactivated_at_gone")
	require.NoError(t, err)

	// When a worker starts.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	// Then each failed list that another follows has a line, and the run ends
	// in error once the list's retries are spent.
	deployment.WaitForJobs(t, recoveryNoticeWorkflow)
	failedRun(t, deployment, recoveryNoticeWorkflow)
	retries := identityjobs.DefaultWaits().StorageRetries.Attempts
	tries := logLines(deployment.Logs(), `level=WARN msg="recovery notice administrators not listed; trying again later"`)
	require.Len(t, tries, retries, "one line per failed list that another follows")
	assert.Contains(t, tries[0], fmt.Sprintf("recovered_id=%d try=1 tries=%d ", recoveredID, retries+1))
	assert.Contains(t, deployment.Logs(), fmt.Sprintf(`msg="recovery notice failed" recovered_id=%d`, recoveredID))
}

// A recovery notice an older build left partway ends on this build: the
// recorded list and send are read back, so the listed administrators whose
// sends it did not record get the alert, and no one else gets mail.
func TestRecoveryNoticeOlderBuild(t *testing.T) {
	t.Parallel()

	// Given four administrators, and a notice job whose list an older build
	// recorded as fourth, recovered, third, with one send recorded.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	markTested(t, deployment)
	recoveredID := adminID(t, deployment)
	insertUser(t, deployment, secondAdminEmail, "admin")
	thirdID := insertUser(t, deployment, thirdAdminEmail, "admin")
	const fourthAdminEmail = "fourth@example.com"
	fourthID := insertUser(t, deployment, fourthAdminEmail, "admin")
	dbosutiltest.LeaveOlderRun(t, api.Config.Database, dbosutiltest.OlderRun{
		Queue:    "amplop.email",
		Workflow: "amplop.recovery-notice",
		Input:    map[string]any{"UserID": recoveredID, "RecoveredAt": "2026-01-02T15:04:05Z"},
		Worker:   "worker",
		Portable: true,
		Steps: []dbosutiltest.OlderStep{
			{Name: "list administrators", Result: []int64{fourthID, recoveredID, thirdID}},
			{Name: "send notice", Result: "sent"},
		},
	})

	// When this build's worker starts.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	// A run still unfinished here means this build's worker did not take or
	// end it: the queue's name, the workflow's name or the application
	// version no longer matches what the older build saved.
	deployment.WaitForJobs(t)

	// Then the recorded send is the recovered administrator's, whom this
	// build puts first, so the fourth and the third get the alert, which
	// names the recovered account and the saved time.
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, "amplop.recovery-notice").Status,
		"this build cannot end the run: a step's name or a saved form changed")
	var recipients []string
	for _, message := range mailServer.Messages() {
		recipients = append(recipients, message.To)
	}
	require.Equal(t, []string{fourthAdminEmail, thirdAdminEmail}, recipients,
		"the unrecorded sends go to the fourth and the third administrator: the saved input's UserID, the list, its order or the recorded send was not read back")
	alert := messageText(t, mailServer.Messages()[0])
	assert.Contains(t, alert, "you are also an administrator", "the fourth administrator did not get the alert")
	assert.Contains(t, alert, "the administrator account "+servertest.AdminEmail, "the alert does not name the recovered account")
	assert.Contains(t, alert, "On 2 January 2026 at 15:04 UTC", "the saved input's RecoveredAt no longer reads back")
	for _, listed := range []int64{recoveredID, fourthID, thirdID} {
		assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=INFO msg="recovery notice" recovered_id=%d user_id=%d outcome=sent`, recoveredID, listed),
			"a listed administrator has no sent line")
	}
	assert.Len(t, logLines(deployment.Logs(), `msg="recovery notice" `), 3, "one line per listed administrator")
}

// noticeServer is a scripted mail server that notes each recipient it is
// asked for and each message it accepts, and refuses a recipient for now
// whenever refuse says so.
type noticeServer struct {
	// refuse is told the recipient and how many times it was asked for,
	// this time included. It may block, e.g. to hold the connection.
	refuse func(to string, tries int) bool

	mu    sync.Mutex
	tries map[string]int
	noted []string
}

// useNoticeServer starts server, saves it as system email through api and
// marks the settings tested.
func useNoticeServer(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, server *noticeServer) {
	t.Helper()
	settings := smtptest.Scripted(t, server.script)
	status, body := saveSystemEmail(t, api, deployment.Admin(t), plainSettings(settings))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	markTested(t, deployment)
}

// script speaks one connection's SMTP. It reads the RCPT line itself,
// since [smtptest.Expect] throws it away.
func (s *noticeServer) script(conn *textproto.Conn) {
	smtptest.Reply(conn, "220 localhost")
	smtptest.Expect(conn, "EHLO")
	smtptest.Reply(conn, "250 localhost")
	smtptest.Expect(conn, "MAIL")
	smtptest.Reply(conn, "250 OK")
	line, err := conn.ReadLine()
	if err != nil {
		return
	}
	// e.g. "RCPT TO:<admin@example.com>"
	to := strings.TrimSuffix(strings.TrimPrefix(line, "RCPT TO:<"), ">")

	if s.refuse(to, s.note("try "+to, to)) {
		smtptest.Reply(conn, "451 4.3.0 try again later")
		return
	}
	smtptest.Reply(conn, "250 OK")
	smtptest.Expect(conn, "DATA")
	smtptest.Reply(conn, "354 Go ahead")
	if _, err := conn.ReadDotBytes(); err != nil {
		return
	}
	s.note("sent "+to, "")
	smtptest.Reply(conn, "250 OK")
	smtptest.Expect(conn, "QUIT")
	smtptest.Reply(conn, "221 Bye")
}

// note adds event and, unless to is empty, counts a try for to, and
// returns to's tries.
func (s *noticeServer) note(event, to string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.noted = append(s.noted, event)
	if to == "" {
		return 0
	}
	if s.tries == nil {
		s.tries = map[string]int{}
	}
	s.tries[to]++
	return s.tries[to]
}

// events returns what the server noted, oldest first.
func (s *noticeServer) events() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.noted...)
}
