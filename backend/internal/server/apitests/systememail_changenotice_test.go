package apitests

import (
	"fmt"
	"net/http"
	"net/textproto"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/dbosutil/dbosutiltest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

const changeNoticeWorkflow = "amplop.system-email-change-notice"

// refuseDelete makes the database refuse to delete replaced settings.
const refuseDelete = `
CREATE FUNCTION refuse_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'delete refused'; END $$;
CREATE TRIGGER refuse_delete BEFORE DELETE ON system_email_replacements FOR EACH ROW EXECUTE FUNCTION refuse_delete()`

// noMailServer returns settings that point at port 1 on this machine, where
// nothing listens. Every test server listens on a port the system picks, from
// a range far above 1, so a send with these settings fails at connect.
func noMailServer() map[string]any {
	return plainSettings(systememail.Server{Host: "127.0.0.1", Port: 1, Security: systememail.SecurityNone})
}

// replaceSystemEmail saves settings through api, as the template's
// administrator.
func replaceSystemEmail(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, settings map[string]any) {
	t.Helper()
	status, body := saveSystemEmail(t, api, deployment.Admin(t), settings)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
}

// replacementCount returns how many replaced settings deployment's database
// keeps.
func replacementCount(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM system_email_replacements").Scan(&count))
	return count
}

// recipientsOf returns whom server's messages went to, oldest first.
func recipientsOf(server *smtptest.Server) []string {
	recipients := []string{}
	for _, message := range server.Messages() {
		recipients = append(recipients, message.To)
	}
	return recipients
}

// A save that replaces saved settings emails every active administrator, a
// never verified one too, through the settings it replaced and never through
// the new ones, though the replaced ones have no passed test, as after a
// failing test message. Then amplop keeps no copy of them.
func TestSystemEmailChangeNotice(t *testing.T) {
	t.Parallel()

	// Given a mail server that takes a sign-in, saved as system email and with
	// no passed test, and beside the template's administrator an unverified
	// one, a deactivated one, and the member.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	unverifiedID := insertUser(t, deployment, secondAdminEmail, "admin")
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE id = $1", unverifiedID)
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE id = $2", deployment.Clock.Now(), insertUser(t, deployment, thirdAdminEmail, "admin"))
	require.NoError(t, err)
	replaced := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
	replaceSystemEmail(t, deployment, api, signInSettings(replaced.Start(t)))
	require.Nil(t, readSystemEmail(t, api, deployment.Admin(t)).TestedAt)

	// When an administrator saves another mail server.
	next := useMailServer(t, api, deployment.Admin(t))
	deployment.WaitForJobs(t)

	// Then the replaced server got one email to each active administrator, the
	// new one none, and the replaced settings are gone.
	assert.ElementsMatch(t, []string{servertest.AdminEmail, secondAdminEmail}, recipientsOf(replaced))
	assert.Empty(t, next.Messages(), "the new settings may be someone else's")
	require.NotEmpty(t, replaced.Messages())
	message := replaced.Messages()[0]
	assert.Equal(t, smtptest.Username, message.SignedIn)
	assert.Equal(t, "amplop@example.com", message.From)
	assert.Regexp(t, `(?m)^From: "?amplop"? <amplop@example.com>`, string(message.Data), "the email lacks the replaced settings' From name")
	assert.Contains(t, string(message.Data), "Subject: amplop's system email settings were changed\r\n")
	assert.Contains(t, messageText(t, message), "were saved from the administrator account "+servertest.AdminEmail+".")
	assert.Zero(t, replacementCount(t, deployment))

	// And the job's input holds no address and no password, and the log says
	// how each email ended, as docker/README.md tells an operator to look.
	adminID := adminID(t, deployment)
	assert.Equal(t, []string{portableInput(t, map[string]any{"ReplacementID": 1, "ActorID": adminID, "SavedAt": deployment.Clock.Now()})},
		savedInputs(t, deployment, changeNoticeWorkflow))
	for _, recipient := range []int64{adminID, unverifiedID} {
		assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=INFO msg="system email change notice" replacement_id=1 user_id=%d outcome=sent`, recipient))
	}
	assert.NotContains(t, deployment.Logs(), smtptest.Password)
}

// An administrator deactivated or deleted once the notice has listed them gets
// nothing, which is no failure.
func TestSystemEmailChangeNoticeRecipientGone(t *testing.T) {
	t.Parallel()

	// Given two more administrators, and a saved mail server that holds the
	// first message until the test lets it go.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	secondID := insertUser(t, deployment, secondAdminEmail, "admin")
	thirdID := insertUser(t, deployment, thirdAdminEmail, "admin")
	held := holdSend(t)
	mailServer := &noticeServer{refuse: func(string, int) bool { held.wait(); return false }}
	useNoticeServer(t, deployment, api, mailServer)

	// When other settings are saved, and while the first message waits, the
	// second administrator is deactivated and the third deleted.
	replaceSystemEmail(t, deployment, api, noMailServer())
	postgrestest.Receive(t, held.arrived, "the notice was never sent")
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE id = $2", deployment.Clock.Now(), secondID)
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), "DELETE FROM users WHERE id = $1", thirdID)
	require.NoError(t, err)
	held.release()
	deployment.WaitForJobs(t)

	// Then only the first got the email.
	assert.Equal(t, []string{"try " + servertest.AdminEmail, "sent " + servertest.AdminEmail}, mailServer.events())
	for _, gone := range []int64{secondID, thirdID} {
		assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=INFO msg="system email change notice" replacement_id=1 user_id=%d outcome="skipped: the account is missing or deactivated"`, gone))
	}
}

// Each of two saves in a row is told of through the settings that save
// replaced, so whoever saves twice does not redirect the first email. The
// saves themselves ask no mail server.
func TestSystemEmailChangeNoticeTwoSaves(t *testing.T) {
	t.Parallel()

	// Given no worker, and three mail servers saved one after another.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	admin := deployment.Admin(t)
	first := useMailServer(t, api, admin)
	second := useMailServer(t, api, admin)
	third := useMailServer(t, api, admin)
	require.Equal(t, 2, replacementCount(t, deployment))
	require.Empty(t, first.Messages())

	// When a worker starts.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then each replaced server got its own save's email.
	assert.Equal(t, []string{servertest.AdminEmail}, recipientsOf(first))
	assert.Equal(t, []string{servertest.AdminEmail}, recipientsOf(second))
	assert.Empty(t, third.Messages())
	assert.Zero(t, replacementCount(t, deployment))
}

// A save with the values already saved is told of too: amplop cannot compare a
// password typed again without opening the saved one.
func TestSystemEmailChangeNoticeSameValues(t *testing.T) {
	t.Parallel()

	// Given saved settings.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	mailServer := &smtptest.Server{Security: systememail.SecurityNone}
	settings := plainSettings(mailServer.Start(t))
	replaceSystemEmail(t, deployment, api, settings)

	// When they are saved again.
	replaceSystemEmail(t, deployment, api, settings)
	deployment.WaitForJobs(t)

	// Then the administrator is emailed.
	assert.Equal(t, []string{servertest.AdminEmail}, recipientsOf(mailServer))
}

// A save that replaces nothing, the first one or a refused one, keeps no copy
// and emails no one.
func TestSystemEmailChangeNoticeNothingReplaced(t *testing.T) {
	t.Parallel()
	// amplop refuses a missing password only once it has read the saved
	// settings.
	lacksPassword := signInSettings(systememail.Server{Host: "smtp.example.com", Port: 587, Security: systememail.SecuritySTARTTLS})
	delete(lacksPassword, "password")
	for _, c := range []struct {
		name     string
		saved    bool // whether settings are saved before
		settings map[string]any
		status   int
	}{
		{"first save", false, noMailServer(), http.StatusOK},
		{"refused save", true, lacksPassword, http.StatusUnprocessableEntity},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given saved settings, or none, as the row says.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			mailServer := &smtptest.Server{Security: systememail.SecurityNone}
			if c.saved {
				replaceSystemEmail(t, deployment, api, plainSettings(mailServer.Start(t)))
			}

			// When an administrator saves the row's settings.
			status, body := saveSystemEmail(t, api, deployment.Admin(t), c.settings)

			// Then nothing is kept or sent.
			require.Equal(t, c.status, status, "body: %s", body)
			deployment.WaitForJobs(t)
			assert.Zero(t, replacementCount(t, deployment))
			assert.Empty(t, savedInputs(t, deployment, changeNoticeWorkflow))
			assert.Empty(t, mailServer.Messages())
		})
	}
}

// A save answers while the replaced mail server leaves the notice waiting.
func TestSystemEmailSaveDoesNotWait(t *testing.T) {
	t.Parallel()

	// Given a saved mail server that holds its first connection.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	held := holdSend(t)
	var once atomic.Bool
	replaceSystemEmail(t, deployment, api, plainSettings(smtptest.Scripted(t, func(conn *textproto.Conn) {
		if once.CompareAndSwap(false, true) {
			held.wait()
		}
		smtptest.Reply(conn, "554 5.3.2 closed for good")
	})))

	// When an administrator saves other settings.
	replaceSystemEmail(t, deployment, api, noMailServer())

	// Then the save answered though the notice still waits.
	postgrestest.Receive(t, held.arrived, "the notice was never sent")
	assert.Equal(t, 1, replacementCount(t, deployment))
	held.release()
	deployment.WaitForJobs(t)
	assert.Zero(t, replacementCount(t, deployment))
}

// A notice ends at once when the replaced server refuses the sign-in, or the
// message for good, since nobody can fix replaced settings; it is tried again
// while a later try can pass, and then gives up. The replaced settings go
// either way.
func TestSystemEmailChangeNoticeEnds(t *testing.T) {
	t.Parallel()
	retried := int32(identityjobs.DefaultWaits().NoticeRetries.Attempts) + 1
	for _, c := range []struct {
		name    string
		signsIn bool
		reply   string // the server's answer to the sign-in or the sender
		tries   int32
		line    string // what the log says of the end
		fails   bool   // whether the run ends in error
	}{
		{"sign-in refused: one try", true, "535 5.7.8 Authentication credentials invalid", 1, `level=WARN msg="system email change notice" replacement_id=1 user_id=%d outcome="failed: could not sign in to the mail server"`, false},
		{"sign-in refused for now: one try", true, "454 4.7.0 Temporary authentication failure", 1, `level=WARN msg="system email change notice" replacement_id=1 user_id=%d outcome="failed: could not sign in to the mail server"`, false},
		{"sender refused for good: one try", false, "553 5.7.1 Sender not allowed", 1, `level=WARN msg="system email change notice" replacement_id=1 user_id=%d outcome="failed: the mail server refused the send for good"`, false},
		{"sender refused for now: tried again, then given up", false, "451 4.3.0 try again later", retried, `level=WARN msg="system email change notice failed" replacement_id=1 user_id=%d err="system email change notice not sent: failed at sender"`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a saved mail server that answers as the row says.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			var tries atomic.Int32
			script := func(conn *textproto.Conn) {
				tries.Add(1)
				smtptest.Reply(conn, "220 localhost")
				smtptest.Expect(conn, "EHLO")
				if c.signsIn {
					smtptest.Reply(conn, "250-localhost", "250 AUTH PLAIN")
					smtptest.Expect(conn, "AUTH")
				} else {
					smtptest.Reply(conn, "250 localhost")
					smtptest.Expect(conn, "MAIL")
				}
				smtptest.Reply(conn, c.reply)
			}
			if c.signsIn {
				replaceSystemEmail(t, deployment, api, signInSettings(smtptest.ScriptedTLS(t, script)))
			} else {
				replaceSystemEmail(t, deployment, api, plainSettings(smtptest.Scripted(t, script)))
			}

			// When other settings are saved.
			replaceSystemEmail(t, deployment, api, noMailServer())

			// Then the notice is tried as often as the row says, and the replaced
			// settings are gone.
			if c.fails {
				deployment.WaitForJobs(t, changeNoticeWorkflow)
			} else {
				deployment.WaitForJobs(t)
			}
			assert.Equal(t, c.tries, tries.Load())
			assert.Contains(t, deployment.Logs(), fmt.Sprintf(c.line, adminID(t, deployment)))
			assert.Contains(t, deployment.Logs(), `msg="system email send failed" purpose="system email change notice"`)
			assert.Zero(t, replacementCount(t, deployment))
		})
	}
}

// A notice that amplop itself cannot send, or cannot read, ends too, and
// leaves the saved settings' passed test as it is.
func TestSystemEmailChangeNoticeUnsendable(t *testing.T) {
	t.Parallel()
	const unusable = `outcome="failed: the address or the saved password is unusable"`
	for _, c := range []struct {
		name   string
		change string // what happens to the database before the notice
		line   string // what the log says of the end
		fails  bool   // whether the run ends in error
	}{
		{"password no key opens", "UPDATE system_email_replacements SET password_ciphertext = set_byte(password_ciphertext, 20, get_byte(password_ciphertext, 20) # 1)", unusable, false},
		{"address no email can go to", "UPDATE users SET email = 'admin' WHERE email = 'admin@example.com'", unusable, false},
		{"replaced settings missing", "DELETE FROM system_email_replacements", `err="read system email change notice: no rows in result set"`, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a waiting notice, and new settings that passed a test.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
			replaced := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
			replaceSystemEmail(t, deployment, api, signInSettings(replaced.Start(t)))
			replaceSystemEmail(t, deployment, api, noMailServer())
			tested := markTested(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), c.change)
			require.NoError(t, err)

			// When a worker takes it.
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

			// Then it ends, nothing is sent or kept, and the new settings still
			// count as tested.
			if c.fails {
				deployment.WaitForJobs(t, changeNoticeWorkflow)
			} else {
				deployment.WaitForJobs(t)
			}
			assert.Contains(t, deployment.Logs(), c.line)
			assert.Empty(t, replaced.Messages())
			assert.Zero(t, replacementCount(t, deployment))
			var testedAt *time.Time
			require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT tested_at FROM system_email").Scan(&testedAt))
			require.NotNil(t, testedAt)
			assert.Equal(t, tested, testedAt.UTC())
		})
	}
}

// Replaced settings go too when the administrators cannot be listed, so no
// email was tried: a run that ended in error is not resumed, and nothing else
// would delete them.
func TestSystemEmailChangeNoticeListGivesUp(t *testing.T) {
	t.Parallel()

	// Given a waiting notice, and the administrators' list made unreadable by
	// renaming a column it reads.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	replaced := useMailServer(t, api, deployment.Admin(t))
	replaceSystemEmail(t, deployment, api, noMailServer())
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE users RENAME COLUMN deactivated_at TO deactivated_at_gone")
	require.NoError(t, err)

	// When a worker starts.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	// Then the run ends in error once the list's retries are spent, with
	// nothing sent or kept.
	deployment.WaitForJobs(t, changeNoticeWorkflow)
	failedRun(t, deployment, changeNoticeWorkflow)
	assert.Empty(t, replaced.Messages())
	assert.Zero(t, replacementCount(t, deployment))
}

// A start needs the key of a replaced password for as long as its notice
// waits, and no longer.
func TestSystemEmailReplacedPasswordKey(t *testing.T) {
	t.Parallel()

	// Given a password sealed under a key of its own, replaced by settings
	// without one while no worker runs, and then a worker whose start counted
	// the password and whose notice went out.
	both := func(role servertest.Role) servertest.CopyOptions {
		return withKeys(role, otherKey+","+firstKey, "")
	}
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, both(servertest.API))
	replaced := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
	replaceSystemEmail(t, deployment, api, signInSettings(replaced.Start(t)))
	replaceSystemEmail(t, deployment, api, noMailServer())
	worker := deployment.StartCopy(t, both(servertest.Worker))
	require.Contains(t, worker.Logs(), openedLine(otherKeyID, 1, `"replaced system email passwords: 1"`))
	deployment.WaitForJobs(t)
	require.Len(t, replaced.Messages(), 1)

	// When another copy starts.
	later := deployment.StartCopy(t, both(servertest.API))

	// Then it finds nothing under the key.
	assert.Contains(t, later.Logs(), openedLine(otherKeyID, 1, "none"))
}

// Replaced settings whose delete keeps failing, e.g. while the database is
// away, are deleted once it works, however long that takes, and the notice
// goes out once.
func TestSystemEmailChangeNoticeDeleteRepeats(t *testing.T) {
	t.Parallel()

	// Given a database that refuses to delete replaced settings.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	replaced := useMailServer(t, api, deployment.Admin(t))
	_, err := deployment.DB.Exec(t.Context(), refuseDelete)
	require.NoError(t, err)

	// When settings are replaced, and the database deletes again only after
	// the delete ran out of retries twice.
	replaceSystemEmail(t, deployment, api, noMailServer())
	const exhausted = `level=WARN msg="replaced system email settings not deleted" replacement_id=1 err="delete replaced system email: ERROR: delete refused`
	require.Eventually(t, func() bool { return strings.Count(deployment.Logs(), exhausted) >= 2 }, time.Minute, 20*time.Millisecond)
	require.Equal(t, 1, replacementCount(t, deployment))
	_, err = deployment.DB.Exec(t.Context(), "DROP TRIGGER refuse_delete ON system_email_replacements")
	require.NoError(t, err)

	// Then the run ends well, with nothing kept and one email sent.
	deployment.WaitForJobs(t)
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, changeNoticeWorkflow).Status)
	assert.Zero(t, replacementCount(t, deployment))
	assert.Equal(t, []string{servertest.AdminEmail}, recipientsOf(replaced))
}

// A wait for the next delete that the job library cannot save ends the run,
// rather than leave it deleting without a pause. The replaced settings then
// stay.
func TestSystemEmailChangeNoticeWaitNotSaved(t *testing.T) {
	t.Parallel()

	// Given a database that refuses to delete replaced settings and to save a
	// wait.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	useMailServer(t, api, deployment.Admin(t))
	_, err := deployment.DB.Exec(t.Context(), refuseDelete+`;
CREATE FUNCTION refuse_wait() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'wait refused'; END $$;
CREATE TRIGGER refuse_wait BEFORE INSERT ON dbos.operation_outputs FOR EACH ROW WHEN (NEW.function_name = 'DBOS.sleep') EXECUTE FUNCTION refuse_wait()`)
	require.NoError(t, err)

	// When settings are replaced.
	replaceSystemEmail(t, deployment, api, noMailServer())

	// Then the run ends in error, after one round of deletes.
	deployment.WaitForJobs(t, changeNoticeWorkflow)
	require.ErrorContains(t, failedRun(t, deployment, changeNoticeWorkflow).Error, "wait refused")
	assert.Len(t, logLines(deployment.Logs(), `msg="replaced system email settings not deleted" `), 1)
	assert.Equal(t, 1, replacementCount(t, deployment))
}

// A worker stopped while it sends the email keeps the replaced settings, so
// the next worker still sends through them, and deletes them after that.
func TestSystemEmailChangeNoticeStoppedSending(t *testing.T) {
	t.Parallel()

	// Given a worker whose first send of the email the replaced mail server
	// holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	held := holdSend(t)
	replaced := &noticeServer{}
	replaced.refuse = func(_ string, tries int) bool {
		if tries > 1 {
			return false
		}
		held.wait()
		return true
	}
	useNoticeServer(t, deployment, api, replaced)
	replaceSystemEmail(t, deployment, api, noMailServer())
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	postgrestest.Receive(t, held.arrived, "the email was never sent")

	// When the worker stops while the send waits, and only then does the
	// mail server answer, and a new worker starts.
	// A failed stop must still let the mail server go, before the
	// cleanups close it, so the stop's failure is only recorded here.
	stopped := record(t, func(t testing.TB) { worker.Stop(t) })
	held.release()
	require.False(t, stopped.Failed(), stopped.Messages())
	kept := replacementCount(t, deployment)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	// Then the stopped worker kept the settings, and the new one sends the
	// email through them and deletes them.
	deployment.WaitForJobs(t)
	assert.Equal(t, 1, kept, "the replaced settings kept by the stopped worker")
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, changeNoticeWorkflow).Status)
	assert.Equal(t, []string{"try " + servertest.AdminEmail, "try " + servertest.AdminEmail, "sent " + servertest.AdminEmail}, replaced.events())
	assert.Zero(t, replacementCount(t, deployment))
}

// A worker stopped while it deletes the replaced settings leaves the delete to
// the next worker, which sends no second email, and logs no failure.
func TestSystemEmailChangeNoticeStopped(t *testing.T) {
	t.Parallel()

	// Given a waiting notice, and a worker that sent it and whose delete waits
	// for a lock the test holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	replaced := useMailServer(t, api, deployment.Admin(t))
	replaceSystemEmail(t, deployment, api, noMailServer())
	holder := takeLocks(t, deployment, "SELECT id FROM system_email_replacements FOR UPDATE")
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the delete did not wait for the row")

	// When the worker stops, and a new one starts once the row is free.
	worker.Stop(t)
	require.NoError(t, holder.Rollback(t.Context()))
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	// Then the new worker deletes the settings and sends nothing, and the
	// stopped one logged no failure.
	deployment.WaitForJobs(t)
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, changeNoticeWorkflow).Status)
	assert.Zero(t, replacementCount(t, deployment))
	assert.Equal(t, []string{servertest.AdminEmail}, recipientsOf(replaced))
	assert.NotContains(t, worker.Logs(), `msg="replaced system email settings not deleted"`)
}

// A change notice an older build left partway ends on this build: the
// recorded steps are read back, so only what they left is done.
func TestSystemEmailChangeNoticeOlderBuild(t *testing.T) {
	t.Parallel()
	sent := dbosutiltest.OlderStep{Name: "send notice", Result: "sent"}
	for _, c := range []struct {
		name       string
		steps      []dbosutiltest.OlderStep // after the list
		recipients []string
		kept       int // how many of the run's own settings stay
	}{
		{"before the second send", []dbosutiltest.OlderStep{sent}, []string{servertest.AdminEmail}, 0},
		// The copy the test left shows that the delete was read back.
		{"after the delete", []dbosutiltest.OlderStep{sent, sent, {Name: "delete replaced settings", Result: struct{}{}}}, []string{}, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given kept settings, those of another save beside them, and a run
			// whose list an older build recorded as the second administrator,
			// then the template's.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
			replaced := &smtptest.Server{Security: systememail.SecurityNone}
			var replacementID int64
			require.NoError(t, deployment.DB.QueryRow(t.Context(), `
INSERT INTO system_email_replacements (host, port, security, from_address, from_name)
VALUES ('127.0.0.1', $1, 'none', 'amplop@example.com', 'amplop') RETURNING id`, replaced.Start(t).Port).Scan(&replacementID))
			_, err := deployment.DB.Exec(t.Context(), `
INSERT INTO system_email_replacements (host, port, security, from_address, from_name)
VALUES ('127.0.0.1', 1, 'none', 'amplop@example.com', 'amplop')`)
			require.NoError(t, err)
			admin := adminID(t, deployment)
			second := insertUser(t, deployment, secondAdminEmail, "admin")
			dbosutiltest.LeaveOlderRun(t, api.Config.Database, dbosutiltest.OlderRun{
				Queue:    "amplop.email",
				Workflow: "amplop.system-email-change-notice",
				Input:    map[string]any{"ReplacementID": replacementID, "ActorID": second, "SavedAt": "2026-01-02T15:04:05Z"},
				Worker:   "worker",
				Portable: true,
				Steps:    append([]dbosutiltest.OlderStep{{Name: "list administrators", Result: []int64{second, admin}}}, c.steps...),
			})

			// When this build's worker starts.
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			deployment.WaitForJobs(t)

			// Then the run ends with only the rest of its work done, and the
			// other save's settings stay.
			assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, "amplop.system-email-change-notice").Status,
				"this build cannot end the run: a step's name or a saved form changed")
			assert.Equal(t, c.recipients, recipientsOf(replaced))
			assert.Equal(t, c.kept+1, replacementCount(t, deployment))
			for _, message := range replaced.Messages() {
				text := messageText(t, message)
				assert.Contains(t, text, "On 2 January 2026 at 15:04 UTC", "the saved input's SavedAt no longer reads back")
				assert.Contains(t, text, "the administrator account "+secondAdminEmail, "the saved input's ActorID no longer reads back")
			}
			for _, listed := range []int64{second, admin} {
				assert.Contains(t, deployment.Logs(), fmt.Sprintf(`user_id=%d outcome=sent`, listed))
			}
		})
	}
}
