package apitests

import (
	"net/http"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/dbosutil/dbosutiltest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

const (
	restoreEmailsPath     = "/api/v0/restore-notice/emails"
	restoreNoticeWorkflow = "amplop.restore-notice"
)

// The subjects of the two emails about a restore, and what tells the text for
// an account whose password stopped from the other. The texts themselves are
// held by internal/identity/restorenotice.
const (
	restoredSubject    = "amplop was restored from a backup"
	maintenanceSubject = "amplop needs an administrator: it was restored from a backup"
	stoppedPassword    = "password you had before the restore no longer works"
	administratorPart  = "You're an administrator, so amplop also shows you what else to check."
)

// refuseUnsent makes the database refuse to record that an email about a
// restore did not go.
const refuseUnsent = `
CREATE FUNCTION refuse_unsent() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'unsent refused'; END $$;
CREATE TRIGGER refuse_unsent BEFORE UPDATE ON restore_notices FOR EACH ROW WHEN (NEW.email = 'unsent') EXECUTE FUNCTION refuse_unsent()`

// The answers of a mail server that refuses a recipient, for now and for good.
const (
	refusedForNow  = "451 4.3.0 try again later"
	refusedForGood = "550 5.1.1 no such mailbox"
)

// restoreEmails is whose email about the last restore is not sent, as the API
// answers it.
type restoreEmails struct {
	Waiting        []string `json:"waiting"`
	Unsent         []string `json:"unsent"`
	AllowedActions []string `json:"allowedActions"`
}

// nobodyLeft is the answer when nobody is listed and system email has passed a
// test.
var nobodyLeft = restoreEmails{Waiting: []string{}, Unsent: []string{}, AllowedActions: []string{"send"}}

// readRestoreEmails returns the list api answers admin.
func readRestoreEmails(t *testing.T, api *servertest.Copy, admin *http.Client) restoreEmails {
	t.Helper()
	var answer struct{ Data restoreEmails }
	getJSON(t, admin, api.URL.JoinPath(restoreEmailsPath).String(), http.StatusOK, &answer)
	return answer.Data
}

// restoreEmailsSend returns a request on api to send the emails about a
// restore.
func restoreEmailsSend(t *testing.T, api *servertest.Copy) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(restoreEmailsPath).String(), "")
}

// sendRestoreEmails has admin send the emails about a restore through api.
func sendRestoreEmails(t *testing.T, api *servertest.Copy, admin *http.Client) {
	t.Helper()
	status, body := sendRequest(t, admin, restoreEmailsSend(t, api))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
}

// restartRestored records that the database of api, the deployment's only copy,
// was restored, and starts a new copy in role on it. The data stays: a restore's
// own load is held by [TestRestoreNotice].
func restartRestored(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, role servertest.Role) *servertest.Copy {
	t.Helper()
	api.Stop(t)
	recordRestore(t, deployment)
	return deployment.StartCopy(t, servertest.CopyOptions{Role: role})
}

// endRestoreMaintenance has admin end a restore's maintenance through api, a
// minute after a test message passed, so members' passwords stop unless they
// are kept.
func endRestoreMaintenance(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, admin *http.Client) {
	t.Helper()
	markTestedSince(t, deployment)
	status, body := sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
}

// markTestedSince sets the saved settings' tested time to a minute after the
// deployment clock's time, so after a restore recorded now.
func markTestedSince(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE system_email SET tested_at = $1", deployment.Clock.Now().Add(time.Minute))
	require.NoError(t, err)
}

// untestSystemEmail clears the saved settings' tested time, as a failed test
// message does.
func untestSystemEmail(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE system_email SET tested_at = NULL")
	require.NoError(t, err)
}

// emailState returns what is saved of the email about the restore to email.
func emailState(t *testing.T, deployment *servertest.Deployment, email string) string {
	t.Helper()
	var state string
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT restore_notices.email FROM restore_notices JOIN users ON users.id = user_id WHERE users.email = $1", email).Scan(&state))
	return state
}

// recipientServer is a scripted mail server that answers each recipient as
// reply says, with a refusal or, for "", by taking the message, which it keeps.
type recipientServer struct {
	// reply is told the recipient and how many times it was asked for, this
	// time included. It may block, e.g. to hold the connection.
	reply func(to string, tries int) string

	mu    sync.Mutex
	tries map[string]int
	taken []smtptest.Message
}

// useRecipientServer starts a [recipientServer] that answers as reply says,
// saves it as system email through api, and marks the settings tested.
func useRecipientServer(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, reply func(to string, tries int) string) *recipientServer {
	t.Helper()
	server := &recipientServer{reply: reply, tries: map[string]int{}}
	status, body := saveSystemEmail(t, api, deployment.Admin(t), plainSettings(smtptest.Scripted(t, server.script)))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	markTested(t, deployment)
	return server
}

// script speaks one connection's SMTP.
func (s *recipientServer) script(conn *textproto.Conn) {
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
	s.mu.Lock()
	s.tries[to]++
	tries := s.tries[to]
	s.mu.Unlock()
	if refusal := s.reply(to, tries); refusal != "" {
		smtptest.Reply(conn, refusal)
		return
	}
	smtptest.Reply(conn, "250 OK")
	smtptest.Expect(conn, "DATA")
	smtptest.Reply(conn, "354 Go ahead")
	data, err := conn.ReadDotBytes()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.taken = append(s.taken, smtptest.Message{To: to, Data: data})
	s.mu.Unlock()
	smtptest.Reply(conn, "250 OK")
	smtptest.Expect(conn, "QUIT")
	smtptest.Reply(conn, "221 Bye")
}

// messages returns the messages the server took, oldest first.
func (s *recipientServer) messages() []smtptest.Message {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.taken)
}

// triesOf returns how many times the server was asked for to.
func (s *recipientServer) triesOf(to string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.tries[to]
}

// A restore emails the administrators at once, with their own text, and the
// end of its maintenance everyone else. Each gets one email, however often the
// button is pressed or maintenance ended, and a deactivated account none.
func TestRestoreNoticeEmails(t *testing.T) {
	t.Parallel()
	// Given a backup with a deactivated member and a deactivated administrator,
	// and system email that had passed a test.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	markTested(t, deployment)
	for email, role := range map[string]string{"gone@example.com": "member", secondAdminEmail: "admin"} {
		_, err := deployment.DB.Exec(t.Context(), deactivateMember, insertUser(t, deployment, email, role))
		require.NoError(t, err)
	}

	// When it is restored and recorded.
	api = restoreBackup(t, deployment, api, true)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then the administrator alone is emailed, also after a press.
	require.Equal(t, []string{servertest.AdminEmail}, recipients(mailServer.Messages()))
	assert.Equal(t, maintenanceSubject, messageSubject(t, mailServer.Messages()[0]))
	admin := signInAdmin(t, deployment, api)
	assert.Equal(t, nobodyLeft, readRestoreEmails(t, api, admin))
	sendRestoreEmails(t, api, admin)
	deployment.WaitForJobs(t)
	require.Len(t, mailServer.Messages(), 1)

	// And once maintenance ended, so is the member.
	endRestoreMaintenance(t, deployment, api, admin)
	deployment.WaitForJobs(t)
	require.Equal(t, []string{servertest.AdminEmail, servertest.MemberEmail}, recipients(mailServer.Messages()))

	// And nobody is again, after a second end and a press.
	endRestoreMaintenance(t, deployment, api, admin)
	sendRestoreEmails(t, api, admin)
	deployment.WaitForJobs(t)
	require.Len(t, mailServer.Messages(), 2)
	assert.Equal(t, restoredSubject, messageSubject(t, mailServer.Messages()[1]))
	assert.Equal(t, nobodyLeft, readRestoreEmails(t, api, admin))
	assert.Contains(t, deployment.Logs(), `level=INFO msg="restore notice" user_id=`)
}

// amplop end-maintenance emails the members too.
func TestEndMaintenanceEmails(t *testing.T) {
	t.Parallel()
	// Given a restore's maintenance, and nobody emailed yet.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	startRestoreMaintenance(t, deployment)
	giveRestoreNotices(t, deployment)
	mailServer := useMailServer(t, api, deployment.Admin(t))
	markTestedSince(t, deployment)

	// When the operator ends it, twice.
	for range 2 {
		_, err := deployment.EndMaintenance(t)
		require.NoError(t, err)
	}
	deployment.WaitForJobs(t)

	// Then
	assert.ElementsMatch(t, []string{servertest.AdminEmail, servertest.MemberEmail}, recipients(mailServer.Messages()))
}

// While system email can't send, nobody is emailed and everyone reads as unsent
// at once, not as on their way until a job gave up. A passed test sends nothing
// by itself; the button then emails each account once, also a member who
// dismissed the notice.
func TestRestoreNoticeEmailsUntested(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		mail func(*testing.T, *servertest.Copy, *http.Client)
	}{
		{"no system email", func(*testing.T, *servertest.Copy, *http.Client) {}},
		{"settings that passed no test", func(t *testing.T, api *servertest.Copy, admin *http.Client) {
			t.Helper()
			useMailServer(t, api, admin)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a restore's maintenance that keeps passwords, and no worker.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			c.mail(t, api, admin)
			startRestoreMaintenance(t, deployment)
			giveRestoreNotices(t, deployment)
			keepPasswords(t, deployment)

			// When an administrator ends it, and presses the button.
			status, body := sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
			require.Equal(t, http.StatusNoContent, status, "body: %s", body)
			everyone := []string{servertest.AdminEmail, servertest.MemberEmail}
			listed := readRestoreEmails(t, api, admin)
			pressed := answerOf(t, admin, restoreEmailsSend(t, api))

			// Then
			assert.Equal(t, restoreEmails{Waiting: []string{}, Unsent: everyone, AllowedActions: []string{}}, listed)
			assertProblem(t, `{"type":"`+systemEmailNotTestedType+`","status":409,"title":"System email not tested",
				"detail":"Save the system email settings and send a test message that passes before emailing anyone about the restore."}`, pressed)
			assert.Empty(t, runStatuses(t, deployment, restoreNoticeWorkflow))

			// And once a test message passed, the press sends.
			dismissRestoreNotice(t, api, deployment.Member(t))
			mailServer := testedMailServer(t, api, admin)
			assert.Equal(t, restoreEmails{Waiting: []string{}, Unsent: everyone, AllowedActions: []string{"send"}}, readRestoreEmails(t, api, admin))
			sendRestoreEmails(t, api, admin)
			sendRestoreEmails(t, api, admin)
			assert.Equal(t, restoreEmails{Waiting: everyone, Unsent: []string{}, AllowedActions: []string{"send"}}, readRestoreEmails(t, api, admin))
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			deployment.WaitForJobs(t)
			assert.ElementsMatch(t, everyone, recipients(mailServer.Messages()[1:]), "after the test message")
			assert.Equal(t, nobodyLeft, readRestoreEmails(t, api, admin))
		})
	}
}

// Only an administrator lists and sends the emails.
func TestRestoreNoticeEmailsForbidden(t *testing.T) {
	t.Parallel()
	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})

	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			// When a member asks.
			got := answerOf(t, deployment.Member(t), jsonRequest(t, method, api.URL.JoinPath(restoreEmailsPath).String(), ""))

			// Then
			require.Equal(t, http.StatusForbidden, got.status, "body: %s", got.body)
			typ, _ := problemOf(t, got.body)
			assert.Equal(t, "/api/v0/problems/forbidden", typ)
		})
	}
}

// An email the mail server does not take is listed as on its way while it is
// tried, and as unsent after; the button then sends it.
func TestRestoreNoticeEmailRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, refusal string
		failures      []string // the workflows whose runs end in error
		tries         int      // 0 for as many as the retries allow
		logged        string
	}{
		{"for good", refusedForGood, nil, 1, `level=WARN msg="restore notice" user_id=`},
		{"until the tries ran out", refusedForNow, []string{restoreNoticeWorkflow}, 0, `level=WARN msg="restore notice failed" user_id=`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a mail server that holds the member's first try, and refuses
			// each one until it is mended.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			admin := deployment.Admin(t)
			held := holdSend(t)
			mended := make(chan struct{})
			mailServer := useRecipientServer(t, deployment, api, func(to string, tries int) string {
				if to != servertest.MemberEmail {
					return ""
				}
				if tries == 1 {
					held.wait()
				}
				select {
				case <-mended:
					return ""
				default:
					return c.refusal
				}
			})
			giveRestoreNotices(t, deployment)

			// When an administrator sends the emails.
			sendRestoreEmails(t, api, admin)
			postgrestest.Receive(t, held.arrived, "the email was never sent")
			during := readRestoreEmails(t, api, admin)
			held.release()
			deployment.WaitForJobs(t, c.failures...)

			// Then
			assert.Contains(t, during.Waiting, servertest.MemberEmail)
			assert.Empty(t, during.Unsent)
			assert.Equal(t, restoreEmails{Waiting: []string{}, Unsent: []string{servertest.MemberEmail}, AllowedActions: []string{"send"}}, readRestoreEmails(t, api, admin))
			if c.tries > 0 {
				assert.Equal(t, c.tries, mailServer.triesOf(servertest.MemberEmail))
			} else {
				assert.Greater(t, mailServer.triesOf(servertest.MemberEmail), 1)
			}
			assert.Contains(t, deployment.Logs(), c.logged)

			// And
			close(mended)
			sendRestoreEmails(t, api, admin)
			deployment.WaitForJobs(t, c.failures...)
			assert.ElementsMatch(t, []string{servertest.AdminEmail, servertest.MemberEmail}, recipients(mailServer.messages()))
			assert.Equal(t, nobodyLeft, readRestoreEmails(t, api, admin))
		})
	}
}

// Which text an account gets is read as its email goes, not as it is saved: by
// whether its password works by then, whether the restore's maintenance still
// lasts, and its role. Each links to amplop and names the day the data is from.
func TestRestoreNoticeEmailText(t *testing.T) {
	t.Parallel()
	const (
		lasts         = "UPDATE maintenance SET active = true, reason = 'restore'"
		ended         = "UPDATE maintenance SET active = false, reason = NULL"
		memberStopped = "UPDATE users SET password_expired_at = now() WHERE role = 'member'"
		memberRenewed = "UPDATE users SET password_expired_at = NULL WHERE role = 'member'"
		// It signs the administrator out, so it comes after the press.
		adminStopped = "UPDATE users SET password_expired_at = now() WHERE role = 'admin'"
	)
	for _, c := range []struct {
		name    string
		before  []string // what holds as the emails are saved
		after   []string // what happens before they go
		to      string
		subject string
		has     []string
		lacks   []string
	}{
		{"a member whose password stopped", []string{memberStopped}, nil, servertest.MemberEmail, restoredSubject,
			[]string{stoppedPassword}, []string{administratorPart}},
		{"a member who set a new one meanwhile", []string{memberStopped}, []string{memberRenewed}, servertest.MemberEmail, restoredSubject,
			nil, []string{stoppedPassword, administratorPart}},
		{"a member whose password was kept", nil, nil, servertest.MemberEmail, restoredSubject,
			nil, []string{stoppedPassword, administratorPart}},
		{"an administrator during the restore's maintenance", []string{lasts}, nil, servertest.AdminEmail, maintenanceSubject,
			nil, []string{stoppedPassword}},
		{"an administrator whose password the restore stopped", []string{lasts}, []string{adminStopped}, servertest.AdminEmail, maintenanceSubject,
			[]string{stoppedPassword}, nil},
		{"an administrator emailed only after the end", []string{lasts}, []string{ended}, servertest.AdminEmail, restoredSubject,
			[]string{administratorPart}, []string{stoppedPassword}},
		{"an administrator emailed only after the end, password stopped", []string{lasts}, []string{ended, adminStopped}, servertest.AdminEmail, restoredSubject,
			[]string{administratorPart, stoppedPassword}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given emails saved while no worker runs, and what happened since.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			markTested(t, deployment)
			giveRestoreNotices(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), "UPDATE database_generation SET data_as_of = '2026-12-28T10:41:00Z'")
			require.NoError(t, err)
			admin := deployment.Admin(t)
			change := func(statements []string) {
				for _, statement := range statements {
					_, err := deployment.DB.Exec(t.Context(), statement)
					require.NoError(t, err)
				}
			}
			change(c.before)
			sendRestoreEmails(t, api, admin)
			change(c.after)

			// When a worker sends them.
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			deployment.WaitForJobs(t)

			// Then
			messages := slices.DeleteFunc(mailServer.Messages(), func(message smtptest.Message) bool { return message.To != c.to })
			require.Len(t, messages, 1)
			assert.Equal(t, c.subject, messageSubject(t, messages[0]))
			text := messageText(t, messages[0])
			assert.Contains(t, text, "\r\n\r\n"+servertest.PublicURL+"\r\n\r\n")
			assert.Contains(t, text, ", from around 28 December 2026.")
			for _, part := range c.has {
				assert.Contains(t, text, part)
			}
			for _, part := range c.lacks {
				assert.NotContains(t, text, part)
			}
		})
	}
}

// An administrator whose first try fails during maintenance, and whose next
// comes after its end, gets the text of after the end, with their own part.
func TestRestoreNoticeEmailLate(t *testing.T) {
	t.Parallel()
	// Given a restore, and a mail server that holds the administrator's first
	// try, then refuses it for now.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	held := holdSend(t)
	mailServer := useRecipientServer(t, deployment, api, func(to string, tries int) string {
		if to != servertest.AdminEmail || tries > 1 {
			return ""
		}
		held.wait()
		return refusedForNow
	})
	api = restartRestored(t, deployment, api, servertest.All)
	postgrestest.Receive(t, held.arrived, "the email was never sent")

	// When maintenance ends meanwhile.
	admin := signInAdmin(t, deployment, api)
	during := readRestoreEmails(t, api, admin)
	endRestoreMaintenance(t, deployment, api, admin)
	held.release()
	deployment.WaitForJobs(t)

	// Then each account got one email of the text after the end.
	assert.Equal(t, restoreEmails{Waiting: []string{servertest.AdminEmail}, Unsent: []string{}, AllowedActions: []string{"send"}}, during)
	texts := map[string]string{}
	for _, message := range mailServer.messages() {
		assert.Equal(t, restoredSubject, messageSubject(t, message))
		texts[message.To] = messageText(t, message)
	}
	require.Len(t, mailServer.messages(), 2)
	assert.Contains(t, texts[servertest.AdminEmail], administratorPart)
	assert.NotContains(t, texts[servertest.MemberEmail], administratorPart)
	assert.Contains(t, deployment.Logs(), `level=WARN msg="restore notice not sent; trying again later" user_id=`)
}

// An email is sent only while the settings count as tested when it goes; one
// that is not is listed as unsent.
func TestRestoreNoticeEmailUntestedMeanwhile(t *testing.T) {
	t.Parallel()
	// Given emails that wait, and settings a test has failed with since.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	markTested(t, deployment)
	giveRestoreNotices(t, deployment)
	sendRestoreEmails(t, api, admin)
	untestSystemEmail(t, deployment)

	// When a worker takes them.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then
	assert.Empty(t, mailServer.Messages())
	assert.Equal(t, restoreEmails{Waiting: []string{}, Unsent: []string{servertest.AdminEmail, servertest.MemberEmail}, AllowedActions: []string{}}, readRestoreEmails(t, api, admin))
}

// An account deactivated while its email waits gets none.
func TestRestoreNoticeEmailDeactivatedMeanwhile(t *testing.T) {
	t.Parallel()
	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	markTested(t, deployment)
	giveRestoreNotices(t, deployment)
	sendRestoreEmails(t, api, admin)
	_, err := deployment.DB.Exec(t.Context(), deactivateMember, memberID(t, deployment, servertest.MemberEmail))
	require.NoError(t, err)

	// When
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then
	assert.Equal(t, []string{servertest.AdminEmail}, recipients(mailServer.Messages()))
	assert.Contains(t, deployment.Logs(), `level=INFO msg="restore notice" user_id=`)
	assert.Contains(t, deployment.Logs(), `outcome="skipped: no email waits for the account, or it is deactivated or gone"`)
	assert.Equal(t, "unsent", emailState(t, deployment, servertest.MemberEmail), "an account active again is listed")
}

// The end of maintenance started by hand emails nobody, also with somebody left
// to email.
func TestRestoreNoticeEmailsByHand(t *testing.T) {
	t.Parallel()
	// Given a restore whose emails did not go, and maintenance started by hand
	// since.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	useMailServer(t, api, admin)
	giveRestoreNotices(t, deployment)
	markTestedSince(t, deployment)
	startMaintenance(t, deployment)

	// When it ends.
	status, body := sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)

	// Then
	assert.Empty(t, runStatuses(t, deployment, restoreNoticeWorkflow))
	assert.Equal(t, restoreEmails{Waiting: []string{}, Unsent: []string{servertest.AdminEmail, servertest.MemberEmail}, AllowedActions: []string{"send"}}, readRestoreEmails(t, api, admin))
}

// An end that is refused because no test has passed since the restore emails
// nobody and leaves everyone as they were. It guards against emails saved
// outside the end's transaction: the refusal undoes those saved inside it.
func TestRestoreNoticeEmailsEndRefused(t *testing.T) {
	t.Parallel()
	// Given settings that passed a test, but not since the restore.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	useMailServer(t, api, admin)
	startRestoreMaintenance(t, deployment)
	giveRestoreNotices(t, deployment)
	markTested(t, deployment)

	// When
	got := answerOf(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))

	// Then
	require.Equal(t, http.StatusConflict, got.status, "body: %s", got.body)
	assertNoneSaved(t, deployment)
}

// assertNoneSaved checks that no run emails anyone about the restore, and that
// everyone is still marked unsent.
func assertNoneSaved(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	assert.Empty(t, runStatuses(t, deployment, restoreNoticeWorkflow))
	for _, email := range []string{servertest.AdminEmail, servertest.MemberEmail} {
		assert.Equal(t, "unsent", emailState(t, deployment, email))
	}
}

// Each restore emails again. One that finds an earlier restore's email still
// waiting cancels it, so nobody gets two.
func TestRestoreNoticeEmailsAgain(t *testing.T) {
	t.Parallel()
	// Given an administrator's email that no worker sent, about a restore.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	markTested(t, deployment)
	api = restartRestored(t, deployment, api, servertest.API)
	require.Equal(t, map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusEnqueued: 1}, runStatuses(t, deployment, restoreNoticeWorkflow))

	// When another restore is recorded.
	api = restartRestored(t, deployment, api, servertest.All)
	deployment.WaitForJobs(t, restoreNoticeWorkflow)

	// Then
	require.Equal(t, []string{servertest.AdminEmail}, recipients(mailServer.Messages()))
	assert.Equal(t, map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusCancelled: 1, dbos.WorkflowStatusSuccess: 1}, runStatuses(t, deployment, restoreNoticeWorkflow))

	// And one after that email was sent brings another.
	restartRestored(t, deployment, api, servertest.All)
	deployment.WaitForJobs(t, restoreNoticeWorkflow)
	assert.Equal(t, []string{servertest.AdminEmail, servertest.AdminEmail}, recipients(mailServer.Messages()))
}

// An email that did not go, while the database refuses to record it, stays on
// its way for longer than one round of tries, and is unsent once the database
// takes it.
func TestRestoreNoticeGiveUpRepeats(t *testing.T) {
	t.Parallel()
	// Given a member the mail server refuses, and such a database.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	admin := deployment.Admin(t)
	useRecipientServer(t, deployment, api, refuseMember)
	giveRestoreNotices(t, deployment)
	_, err := deployment.DB.Exec(t.Context(), refuseUnsent)
	require.NoError(t, err)

	// When the emails are sent, and two rounds failed.
	sendRestoreEmails(t, api, admin)
	const exhausted = `level=WARN msg="unsent restore notice not recorded" user_id=`
	require.Eventually(t, func() bool { return strings.Count(deployment.Logs(), exhausted) >= 2 }, time.Minute, 20*time.Millisecond)
	during := emailState(t, deployment, servertest.MemberEmail)
	_, err = deployment.DB.Exec(t.Context(), "DROP TRIGGER refuse_unsent ON restore_notices")
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	// Then
	assert.Equal(t, "waiting", during)
	assert.Equal(t, []string{servertest.MemberEmail}, readRestoreEmails(t, api, admin).Unsent)
	assert.Contains(t, deployment.Logs(), `err="record how the email about the restore ended: ERROR: unsent refused`)
}

// refuseMember is a [recipientServer]'s answer that refuses the member for good.
func refuseMember(to string, _ int) string {
	if to == servertest.MemberEmail {
		return refusedForGood
	}
	return ""
}

// A wait for the next give up that the job library cannot save ends the run,
// rather than leave it trying without a pause.
func TestRestoreNoticeGiveUpWaitNotSaved(t *testing.T) {
	t.Parallel()
	// Given a database that refuses to record an unsent email and to save a wait.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	useRecipientServer(t, deployment, api, refuseMember)
	giveRestoreNotices(t, deployment)
	_, err := deployment.DB.Exec(t.Context(), refuseUnsent+`;
CREATE FUNCTION refuse_wait() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'wait refused'; END $$;
CREATE TRIGGER refuse_wait BEFORE INSERT ON dbos.operation_outputs FOR EACH ROW WHEN (NEW.function_name = 'DBOS.sleep') EXECUTE FUNCTION refuse_wait()`)
	require.NoError(t, err)

	// When
	sendRestoreEmails(t, api, deployment.Admin(t))

	// Then
	deployment.WaitForJobs(t, restoreNoticeWorkflow)
	assert.Equal(t, 1, runStatuses(t, deployment, restoreNoticeWorkflow)[dbos.WorkflowStatusError])
	assert.Len(t, logLines(deployment.Logs(), `msg="unsent restore notice not recorded" `), 1)
}

// A worker stopped while it sends an email leaves it to the next worker, which
// sends it, and logs no failure.
func TestRestoreNoticeStoppedSending(t *testing.T) {
	t.Parallel()
	// Given a worker whose first try at the member the mail server holds, and
	// which has recorded the administrator's email: a stop before that would send
	// it again.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	held := holdSend(t)
	mailServer := useRecipientServer(t, deployment, api, func(to string, tries int) string {
		if to != servertest.MemberEmail || tries > 1 {
			return ""
		}
		held.wait()
		return refusedForNow
	})
	giveRestoreNotices(t, deployment)
	sendRestoreEmails(t, api, deployment.Admin(t))
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	postgrestest.Receive(t, held.arrived, "the email was never sent")
	require.Eventually(t, func() bool { return emailState(t, deployment, servertest.AdminEmail) == "sent" }, time.Minute, 20*time.Millisecond)

	// When the worker stops, only then the mail server answers, and a new worker
	// starts. A failed stop must still let the mail server go, so its failure is
	// only recorded here.
	stopped := record(t, func(t testing.TB) { worker.Stop(t) })
	held.release()
	require.False(t, stopped.Failed(), stopped.Messages())
	during := emailState(t, deployment, servertest.MemberEmail)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then
	assert.Equal(t, "waiting", during)
	assert.ElementsMatch(t, []string{servertest.AdminEmail, servertest.MemberEmail}, recipients(mailServer.messages()))
	assert.NotContains(t, worker.Logs(), "restore notice failed")
}

// A worker stopped while it records an unsent email leaves that to the next
// worker, which tries no second send, and logs no failure.
func TestRestoreNoticeStoppedGivingUp(t *testing.T) {
	t.Parallel()
	// Given a worker that waits to record the member's email as unsent, behind a
	// lock the test takes while the mail server holds the send.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	held := holdSend(t)
	mailServer := useRecipientServer(t, deployment, api, func(to string, tries int) string {
		if to == servertest.MemberEmail {
			held.wait()
		}
		return refuseMember(to, tries)
	})
	giveRestoreNotices(t, deployment)
	sendRestoreEmails(t, api, deployment.Admin(t))
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	postgrestest.Receive(t, held.arrived, "the email was never sent")
	holder := takeLocks(t, deployment, "SELECT user_id FROM restore_notices WHERE user_id = $1 FOR UPDATE", memberID(t, deployment, servertest.MemberEmail))
	held.release()
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the give up did not wait for the row")

	// When the worker stops, and a new one starts once the row is free.
	worker.Stop(t)
	require.NoError(t, holder.Rollback(t.Context()))
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then
	assert.Equal(t, "unsent", emailState(t, deployment, servertest.MemberEmail))
	assert.Equal(t, 1, mailServer.triesOf(servertest.MemberEmail))
	assert.NotContains(t, worker.Logs(), "unsent restore notice not recorded")
}

// An email an older build left partway ends on this build: the recorded send is
// read back, so nothing goes twice, and only an email that still waits is ended
// as unsent. A sent one, which such a run finds after a crash, stays sent and
// does not go again.
func TestRestoreNoticeOlderBuild(t *testing.T) {
	t.Parallel()
	const refused = "failed: the mail server refused the address for good"
	for _, c := range []struct {
		name  string
		state string // of the email, as the run is resumed
		steps []dbosutiltest.OlderStep
		sent  []string
		ends  string
	}{
		{"before the send", "waiting", nil, []string{servertest.MemberEmail}, "sent"},
		{"after the send, before its step was recorded", "sent", nil, []string{}, "sent"},
		{"after a refused send", "waiting", []dbosutiltest.OlderStep{{Name: "send notice", Result: refused}}, []string{}, "unsent"},
		{"after a refused send, sent since", "sent", []dbosutiltest.OlderStep{{Name: "send notice", Result: refused}}, []string{}, "sent"},
		{"after the give up, sent anew", "waiting", []dbosutiltest.OlderStep{{Name: "send notice", Result: refused}, {Name: "give up", Result: struct{}{}}}, []string{}, "waiting"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			markTested(t, deployment)
			giveRestoreNotices(t, deployment)
			member := memberID(t, deployment, servertest.MemberEmail)
			_, err := deployment.DB.Exec(t.Context(), "UPDATE restore_notices SET email = $1 WHERE user_id = $2", c.state, member)
			require.NoError(t, err)
			dbosutiltest.LeaveOlderRun(t, api.Config.Database, dbosutiltest.OlderRun{
				Queue: "amplop.email", Workflow: "amplop.restore-notice", Input: map[string]any{"UserID": member},
				Worker: "worker", Portable: true, Steps: c.steps,
			})

			// When this build's worker starts.
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			deployment.WaitForJobs(t)

			// Then
			assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, "amplop.restore-notice").Status,
				"this build cannot end the run: a step's name or a saved form changed")
			assert.Equal(t, c.sent, recipients(mailServer.Messages()))
			assert.Equal(t, c.ends, emailState(t, deployment, servertest.MemberEmail))
		})
	}
}

// Two presses at once send one email each: the second waits for the first and
// finds the emails on their way.
func TestRestoreNoticeEmailsAtOnce(t *testing.T) {
	t.Parallel()
	// Given two presses that wait for the accounts' rows.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	useMailServer(t, api, admin)
	markTested(t, deployment)
	giveRestoreNotices(t, deployment)
	holder := takeLocks(t, deployment, "SELECT user_id FROM restore_notices FOR UPDATE")
	var first, second awayAnswer
	presses := []<-chan error{
		postgrestest.Blocked(t, deployment.DB, sendInto(&first, admin, restoreEmailsSend(t, api)), "the first press did not wait"),
		postgrestest.Blocked(t, deployment.DB, sendInto(&second, admin, restoreEmailsSend(t, api)), "the second press did not wait"),
	}

	// When they go on.
	require.NoError(t, holder.Rollback(t.Context()))
	for _, press := range presses {
		require.NoError(t, postgrestest.Receive(t, press, "a press did not end"))
	}

	// Then
	assert.Equal(t, http.StatusNoContent, first.status, "body: %s", first.body)
	assert.Equal(t, http.StatusNoContent, second.status, "body: %s", second.body)
	assert.Equal(t, map[dbos.WorkflowStatusType]int{dbos.WorkflowStatusEnqueued: 2}, runStatuses(t, deployment, restoreNoticeWorkflow))
}

// A press that fails answers 500 and logs why. It saves no email, and everyone
// stays unsent, never as if the emails were on their way.
func TestRestoreNoticeEmailsPressFails(t *testing.T) {
	t.Parallel()
	const refuse = `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
		CREATE `
	for _, c := range []struct {
		name, change string
		undo         string // what lets the test read the emails again
		logged       string
	}{
		{"system email can't be read", "ALTER TABLE system_email RENAME COLUMN tested_at TO hidden",
			"", "read system email: "},
		{"the emails can't be read", "ALTER TABLE restore_notices RENAME COLUMN email TO hidden",
			"ALTER TABLE restore_notices RENAME COLUMN hidden TO email", "list the emails about the restore: "},
		{"an email can't be marked", refuse + "TRIGGER refuse BEFORE UPDATE ON restore_notices FOR EACH ROW EXECUTE FUNCTION refuse()",
			"", "mark the email about the restore: "},
		{"an email can't be saved", refuse + "TRIGGER refuse BEFORE INSERT ON dbos.workflow_status FOR EACH ROW EXECUTE FUNCTION refuse()",
			"", "save the email about the restore: "},
		{"the commit is refused", refuse + "CONSTRAINT TRIGGER refuse AFTER UPDATE ON restore_notices DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse()",
			"", "ERROR: refused"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			useMailServer(t, api, deployment.Admin(t))
			markTested(t, deployment)
			giveRestoreNotices(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), c.change)
			require.NoError(t, err)

			// When
			status, body := sendRequest(t, deployment.Admin(t), servertest.ExpectStatus(restoreEmailsSend(t, api), http.StatusInternalServerError))

			// Then
			assert.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.Contains(t, deployment.Logs(), c.logged)
			_, err = deployment.DB.Exec(t.Context(), c.undo)
			require.NoError(t, err)
			assertNoneSaved(t, deployment)
		})
	}
}

// An email whose account, time, or end can't be read or saved is tried again,
// and the run ends in error with the reason logged.
func TestRestoreNoticeEmailFails(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, change, logged string }{
		{"the account can't be read", "ALTER TABLE users RENAME COLUMN password_expired_at TO hidden", "read the recipient of the restore notice: "},
		{"the time can't be read", "ALTER TABLE database_generation RENAME COLUMN data_as_of TO hidden", "read the last restore: "},
		{"that it went can't be saved", `CREATE FUNCTION refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'refused'; END $$;
			CREATE TRIGGER refuse BEFORE UPDATE ON restore_notices FOR EACH ROW WHEN (NEW.email = 'sent') EXECUTE FUNCTION refuse()`,
			"record how the email about the restore ended: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given emails that wait.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			useMailServer(t, api, admin)
			markTested(t, deployment)
			giveRestoreNotices(t, deployment)
			sendRestoreEmails(t, api, admin)
			_, err := deployment.DB.Exec(t.Context(), c.change)
			require.NoError(t, err)

			// When
			worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			deployment.WaitForJobs(t, restoreNoticeWorkflow)

			// Then
			failed := logLines(worker.Logs(), `level=WARN msg="restore notice failed" `)
			require.Len(t, failed, 2)
			assert.Contains(t, failed[0], c.logged)
			assert.Equal(t, "unsent", emailState(t, deployment, servertest.MemberEmail))
		})
	}
}
