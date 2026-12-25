package apitests

import (
	"fmt"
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

	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/dbosutil/dbosutiltest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// linkServer is a scripted mail server that keeps each message it reads,
// also one it then refuses.
type linkServer struct {
	// reply answers the nth message, counted from one, after its final dot;
	// "" hangs up without an answer. It may block, e.g. to hold the send.
	reply func(n int) string

	mu   sync.Mutex
	read []smtptest.Message
}

// useLinkServer starts server and saves it as system email through api, as
// the administrator.
func useLinkServer(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, server *linkServer) {
	t.Helper()
	status, body := saveSystemEmail(t, api, deployment.Admin(t), plainSettings(smtptest.Scripted(t, server.script)))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
}

// script speaks one connection's SMTP.
func (s *linkServer) script(conn *textproto.Conn) {
	smtptest.Reply(conn, "220 localhost")
	smtptest.Expect(conn, "EHLO")
	smtptest.Reply(conn, "250 localhost")
	smtptest.Expect(conn, "MAIL")
	smtptest.Reply(conn, "250 OK")
	smtptest.Expect(conn, "RCPT")
	smtptest.Reply(conn, "250 OK")
	smtptest.Expect(conn, "DATA")
	smtptest.Reply(conn, "354 Go ahead")
	data, err := conn.ReadDotBytes()
	if err != nil {
		return
	}
	s.mu.Lock()
	s.read = append(s.read, smtptest.Message{Data: data})
	n := len(s.read)
	s.mu.Unlock()

	reply := s.reply(n)
	if reply == "" {
		return
	}
	smtptest.Reply(conn, reply)
	smtptest.Expect(conn, "QUIT")
	smtptest.Reply(conn, "221 Bye")
}

// secrets returns the reset link's secret of each message the server read,
// oldest first.
func (s *linkServer) secrets(t *testing.T) []string {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	secrets := make([]string, len(s.read))
	for i, message := range s.read {
		secrets[i] = linkSecret(t, message, resetPasswordPath)
	}
	return secrets
}

// accountLinkCount returns how many links count toward the member's limits.
func accountLinkCount(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	return savedRows(t, deployment, "SELECT count(linked_at) FROM password_reset_attempts WHERE user_id IS NOT NULL")
}

// clientRequestCount returns how many requests count toward a client's
// limit.
func clientRequestCount(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	return savedRows(t, deployment, "SELECT count(client_prefix) FROM password_reset_attempts")
}

// requestIDs returns the attributes by which the link job's lines name the
// one request made, the only saved attempt with a client, and the account
// with the ID user, 0 for none.
func requestIDs(t *testing.T, deployment *servertest.Deployment, user int64) string {
	t.Helper()
	var attempt int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT min(id) FROM password_reset_attempts WHERE client_prefix IS NOT NULL").Scan(&attempt))
	return fmt.Sprintf("attempt_id=%d user_id=%d", attempt, user)
}

// logLines returns the lines of logs that hold substr.
func logLines(logs, substr string) []string {
	var lines []string
	for line := range strings.Lines(logs) {
		if strings.Contains(line, substr) {
			lines = append(lines, line)
		}
	}
	return lines
}

// failedRun returns the only run of workflow, which must have ended in
// error, with its error.
func failedRun(t *testing.T, deployment *servertest.Deployment, workflow string) dbos.WorkflowStatus {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(workflow), dbos.WithFilterLoadOutput(true))
	require.NoError(t, err)
	require.Len(t, runs, 1)
	require.Equal(t, dbos.WorkflowStatusError, runs[0].Status)
	return runs[0]
}

// assertOwnProblemLines asserts that every line of logs at warning or error
// has one of msgs, which are amplop's own, so a line a library adds beside
// them, e.g. DBOS's warning about an error's type, fails the test.
func assertOwnProblemLines(t *testing.T, logs string, msgs ...string) {
	t.Helper()
	var others []string
	for line := range strings.Lines(logs) {
		if !strings.Contains(line, "level=WARN") && !strings.Contains(line, "level=ERROR") {
			continue
		}
		if !slices.ContainsFunc(msgs, func(msg string) bool { return strings.Contains(line, `msg="`+msg+`"`) }) {
			others = append(others, strings.TrimSuffix(line, "\n"))
		}
	}
	assert.Empty(t, others, "a warning or error that is not amplop's own")
}

// assertPortableErrors asserts that each of errs, read from a run saved as
// portable JSON, is DBOS's error type for one, which DBOS's docs promise
// (https://docs.dbos.dev/explanations/portable-workflows, "Reading Portable
// Errors").
func assertPortableErrors(t *testing.T, errs ...error) {
	t.Helper()
	for _, err := range errs {
		var portable *dbos.PortableWorkflowError
		assert.ErrorAs(t, err, &portable)
	}
}

// requireMemberID requires that the member's ID is want, which a test's
// literal input names.
func requireMemberID(t *testing.T, deployment *servertest.Deployment, want int64) {
	t.Helper()
	require.Equal(t, want, memberID(t, deployment, servertest.MemberEmail), "the literal input names the member")
}

// A link the mail server refuses for now is sent again until it is taken,
// the same link each time, so the request counts once for the account and
// once for its client. Each refused try is logged with the request and the
// member, and the log holds neither the server's reply, which can quote the
// message, nor the link.
func TestPasswordResetLinkRetried(t *testing.T) {
	t.Parallel()

	// Given a mail server that reads each message and refuses the first two
	// for now.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	mailServer := &linkServer{reply: func(n int) string {
		if n <= 2 {
			return "451 4.3.0 try again later"
		}
		return "250 OK"
	}}
	useLinkServer(t, deployment, api, mailServer)

	// When the member asks for a link.
	askResetLink(t, deployment, api, servertest.MemberEmail)
	deployment.WaitForJobs(t)

	// Then the third try sends the one link, each refused try has its line,
	// and the link completes a reset.
	secrets := mailServer.secrets(t)
	require.Len(t, secrets, 3)
	assert.Equal(t, []string{secrets[0], secrets[0], secrets[0]}, secrets, "a retry mailed another link")
	assert.Len(t, resetLinkRows(t, deployment), 1)
	assert.Equal(t, 1, accountLinkCount(t, deployment))
	assert.Equal(t, 1, clientRequestCount(t, deployment))
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)
	refused := logLines(deployment.Logs(), `msg="password reset link not sent; trying again later"`)
	require.Len(t, refused, 2)
	for _, line := range refused {
		assert.Contains(t, line, requestIDs(t, deployment, memberID(t, deployment, servertest.MemberEmail)))
	}
	assert.Contains(t, deployment.Logs(), `level=INFO msg="password reset link" `+requestIDs(t, deployment, memberID(t, deployment, servertest.MemberEmail))+` outcome=sent`)
	assert.NotContains(t, deployment.Logs(), "try again later")
	for _, secret := range secrets {
		assert.NotContains(t, deployment.Logs(), secret)
	}
	status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secrets[2], servertest.MemberEmail, chosenPassword))
	assert.Equal(t, http.StatusOK, status, "body: %s", body)
	deployment.WaitForJobs(t)
}

// A link that retrying cannot send, or whose sign-in the mail server
// refuses, ends its job after one try, with a warning that names the
// request, the member and the reason. One that no account may get is no
// problem, so its line is no warning; it names which reason it was, and the
// wait of an account over its limits.
func TestPasswordResetLinkOutcomes(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		prepare func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy)
		email   string // asked for, one without an account; the member's when empty
		sends   int    // sends that failed, by system email's log
		level   string
		outcome string // to the line's end, as the log quotes it
	}{
		{
			name: "system email not configured",
			prepare: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				t.Helper()
				_, err := deployment.DB.Exec(t.Context(), "DELETE FROM system_email")
				require.NoError(t, err)
			},
			level: "WARN", outcome: `"skipped: system email is not configured"`,
		},
		{
			name: "saved password unusable",
			prepare: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
				t.Helper()
				mailServer := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
				status, body := saveSystemEmail(t, api, deployment.Admin(t), signInSettings(mailServer.Start(t)))
				require.Equal(t, http.StatusOK, status, "body: %s", body)
				_, err := deployment.DB.Exec(t.Context(), "UPDATE system_email SET password_key_id = '9'")
				require.NoError(t, err)
			},
			level: "WARN", outcome: `"failed: the address or the saved password is unusable"`,
		},
		{
			name: "recipient refused for good",
			prepare: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
				t.Helper()
				mailServer := &smtptest.Server{Security: systememail.SecurityNone, RejectRcpt: true}
				status, body := saveSystemEmail(t, api, deployment.Admin(t), plainSettings(mailServer.Start(t)))
				require.Equal(t, http.StatusOK, status, "body: %s", body)
			},
			sends: 1,
			level: "WARN", outcome: `"failed: the mail server refused the address for good"`,
		},
		{
			name: "sign-in refused for good", prepare: refuseSignIn("535 5.7.8 Authentication credentials invalid"),
			sends: 1,
			level: "WARN", outcome: `"failed: could not sign in to the mail server"`,
		},
		{
			name: "sign-in refused for now", prepare: refuseSignIn("454 4.7.0 Temporary authentication failure"),
			sends: 1,
			level: "WARN", outcome: `"failed: could not sign in to the mail server"`,
		},
		{
			name: "From address refused for good",
			prepare: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
				t.Helper()
				mailServer := &smtptest.Server{Security: systememail.SecurityNone, RejectMail: true}
				status, body := saveSystemEmail(t, api, deployment.Admin(t), plainSettings(mailServer.Start(t)))
				require.Equal(t, http.StatusOK, status, "body: %s", body)
			},
			sends: 1,
			level: "WARN", outcome: `"failed: the mail server refused the send for good"`,
		},
		{
			name: "account deactivated",
			prepare: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				t.Helper()
				_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE email = $1", servertest.MemberEmail)
				require.NoError(t, err)
			},
			level: "INFO", outcome: `"skipped: the user is gone or deactivated"`,
		},
		{
			name: "no account", email: "kate@example.org",
			level: "INFO", outcome: `"skipped: no account has the email"`,
		},
		{
			name: "account's email not verified",
			prepare: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				t.Helper()
				_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE email = $1", servertest.MemberEmail)
				require.NoError(t, err)
			},
			level: "INFO", outcome: `"skipped: the account's email is not verified"`,
		},
		{
			// Its links of 20 minutes ago leave the hour's window in 40.
			name: "account over its limits",
			prepare: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				t.Helper()
				_, err := deployment.DB.Exec(t.Context(), saveLinkAttempts, passwordreset.MaxBurstLinks, memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now().Add(-20*time.Minute))
				require.NoError(t, err)
			},
			level: "INFO", outcome: `"skipped: the account is over its limits" wait=` + (passwordreset.BurstWindow - 20*time.Minute).String(),
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given what the row's name says of system email or the account.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			if c.prepare != nil {
				c.prepare(t, deployment, api)
			}
			email, user := servertest.MemberEmail, memberID(t, deployment, servertest.MemberEmail)
			if c.email != "" {
				email, user = c.email, 0
			}

			// When a link is asked for.
			askResetLink(t, deployment, api, email)
			deployment.WaitForJobs(t)

			// Then the job ends without a retry, its outcome in the log.
			assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)
			lines := logLines(deployment.Logs(), `msg="password reset link"`)
			require.Len(t, lines, 1)
			assert.Contains(t, lines[0], fmt.Sprintf("level=%s msg=\"password reset link\" %s outcome=%s\n", c.level, requestIDs(t, deployment, user), c.outcome))
			assert.Len(t, logLines(deployment.Logs(), `msg="system email send failed"`), c.sends)
		})
	}
}

// refuseSignIn returns a function that saves, as system email, a mail server
// that answers every sign-in with reply.
func refuseSignIn(reply string) func(*testing.T, *servertest.Deployment, *servertest.Copy) {
	return func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
		t.Helper()
		status, body := saveSystemEmail(t, api, deployment.Admin(t), signInSettings(smtptest.ScriptedTLS(t, func(conn *textproto.Conn) {
			smtptest.Reply(conn, "220 localhost")
			smtptest.Expect(conn, "EHLO")
			smtptest.Reply(conn, "250-localhost", "250 AUTH PLAIN")
			smtptest.Expect(conn, "AUTH")
			smtptest.Reply(conn, reply)
		})))
		require.Equal(t, http.StatusOK, status, "body: %s", body)
	}
}

// A link whose every send goes unanswered is tried as often as the job's
// retries say, each time with the one link, which counts once. The job then
// ends in error, readable in DBOS's tables, and the log names the request,
// the member and where the send failed, with no line of a library's beside
// amplop's own.
func TestPasswordResetLinkGivesUp(t *testing.T) {
	t.Parallel()

	// Given a mail server that reads each message to its end and hangs up
	// without an answer.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	mailServer := &linkServer{reply: func(int) string { return "" }}
	useLinkServer(t, deployment, api, mailServer)
	before := len(deployment.Logs())

	// When the member asks for a link.
	askResetLink(t, deployment, api, servertest.MemberEmail)
	deployment.WaitForJobs(t, resetLinkWorkflow)
	logs := deployment.Logs()[before:]

	// Then every try mailed the one link, and the run ended in error, its
	// send unconfirmed, since the message may still arrive.
	secrets := mailServer.secrets(t)
	require.NotEmpty(t, secrets)
	assert.Len(t, secrets, identityjobs.DefaultWaits().LinkRetries.Attempts+1)
	for _, secret := range secrets[1:] {
		assert.Equal(t, secrets[0], secret, "a retry mailed another link")
	}
	assert.Len(t, resetLinkRows(t, deployment), 1)
	assert.Equal(t, 1, accountLinkCount(t, deployment))
	run := failedRun(t, deployment, resetLinkWorkflow)
	steps, err := dbos.GetWorkflowSteps(deployment.Jobs(t), run.ID)
	require.NoError(t, err)
	require.Len(t, steps, 1)
	require.EqualError(t, steps[0].Error, "password reset link not sent: failed at connect, unconfirmed")
	assertPortableErrors(t, steps[0].Error, run.Error)
	failures := logLines(logs, `level=WARN msg="password reset link failed"`)
	require.Len(t, failures, 1)
	assert.Contains(t, failures[0], requestIDs(t, deployment, memberID(t, deployment, servertest.MemberEmail)))
	assert.Contains(t, failures[0], "failed at connect, unconfirmed")
	assertOwnProblemLines(t, logs, "system email send failed", "password reset link not sent; trying again later", "password reset link failed")
}

// holdFirstLink starts, as system email, a mail server that reads the first
// message and holds its answer, answer, "" for none, until the returned
// function is called; it takes every later message. It asks for a link for
// the member, and returns once the server holds it.
func holdFirstLink(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, answer string) (*linkServer, func()) {
	t.Helper()
	held := holdSend(t)
	mailServer := &linkServer{reply: func(n int) string {
		if n > 1 {
			return "250 OK"
		}
		held.wait()
		return answer
	}}
	useLinkServer(t, deployment, api, mailServer)
	askResetLink(t, deployment, api, servertest.MemberEmail)
	postgrestest.Receive(t, held.arrived, "the link was never sent")
	return mailServer, held.release
}

// A link that stops working while its job waits for another try is not
// mailed again, and the job ends with a line that says so, at info, since
// nothing is left to send.
func TestPasswordResetLinkInvalidMeanwhile(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		answer    string // the mail server's to the first send
		meanwhile func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, secret string)
	}{
		{
			// The message arrived though its send went unanswered.
			name: "used",
			meanwhile: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, secret string) {
				t.Helper()
				status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
				require.Equal(t, http.StatusOK, status, "body: %s", body)
			},
		},
		{
			name: "member deactivated", answer: "451 4.3.0 try again later",
			meanwhile: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, _ string) {
				t.Helper()
				status, body := changeMember(t, api, deployment.Admin(t), memberID(t, deployment, servertest.MemberEmail), "deactivate")
				require.Equal(t, http.StatusOK, status, "body: %s", body)
			},
		},
		{
			name: "expired", answer: "451 4.3.0 try again later",
			meanwhile: func(_ *testing.T, deployment *servertest.Deployment, _ *servertest.Copy, _ string) {
				deployment.Clock.Advance(passwordreset.LinkLifetime)
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a link whose first send the mail server holds, the
			// message read, and will not confirm.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			mailServer, release := holdFirstLink(t, deployment, api, c.answer)

			// When the link stops working before the next try.
			c.meanwhile(t, deployment, api, mailServer.secrets(t)[0])
			release()
			deployment.WaitForJobs(t)

			// Then no other link is mailed, and the job's line says why.
			mailServer.mu.Lock()
			defer mailServer.mu.Unlock()
			links := 0
			for _, message := range mailServer.read {
				if strings.Contains(messageText(t, message), resetPasswordPath) {
					links++
				}
			}
			assert.Equal(t, 1, links, "a link that no longer works was mailed")
			assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)
			assert.Len(t, logLines(deployment.Logs(), `msg="password reset link not sent; trying again later"`), 1)
			assert.Contains(t, deployment.Logs(), `level=INFO msg="password reset link" `+requestIDs(t, deployment, memberID(t, deployment, servertest.MemberEmail))+
				` outcome="skipped: the link stopped working before the next try"`)
		})
	}
}

// A try that cannot read whether the link still works mails nothing and is
// a failed try, so a job whose every later try fails so ends in error.
func TestPasswordResetLinkUnreadable(t *testing.T) {
	t.Parallel()

	// Given a link whose first send the mail server holds and then refuses
	// for now.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	mailServer, release := holdFirstLink(t, deployment, api, "451 4.3.0 try again later")

	// When the saved links cannot be read from the next try on.
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE password_reset_links RENAME TO password_reset_links_gone")
	require.NoError(t, err)
	release()
	deployment.WaitForJobs(t, resetLinkWorkflow)

	// Then nothing more is mailed, and the run ends in storage's error after
	// every try.
	assert.Len(t, mailServer.secrets(t), 1, "a link was mailed unread")
	require.ErrorContains(t, failedRun(t, deployment, resetLinkWorkflow).Error, "read password reset link")
	assert.Len(t, logLines(deployment.Logs(), `msg="password reset link not sent; trying again later"`), identityjobs.DefaultWaits().LinkRetries.Attempts)
}

// A worker stopped during a send leaves the job to the next worker, which
// mails a second link for the same request: it counts for the account and
// not for the client. The stopped worker logs no failure, since a stop is
// no failure of the send.
func TestPasswordResetLinkStopped(t *testing.T) {
	t.Parallel()

	// Given a worker whose first send of the link the mail server holds, the
	// message read and unanswered.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	mailServer, release := holdFirstLink(t, deployment, api, "")

	// When the worker stops while the send waits, and a new one starts. The
	// mail server lets go only once the stop is over, and also after a
	// failed one, which is why its failure is recorded here.
	stopped := record(t, func(t testing.TB) { worker.Stop(t) })
	release()
	require.False(t, stopped.Failed(), stopped.Messages())
	left := runStatus(t, deployment, resetLinkWorkflow)
	require.Equal(t, dbos.WorkflowStatusPending, left.Status)
	steps, err := dbos.GetWorkflowSteps(deployment.Jobs(t), left.ID)
	require.NoError(t, err)
	require.Empty(t, steps, "the stop came after the step")
	next := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t)

	// Then the new worker mails another link, and the stopped one logged no
	// failure.
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)
	secrets := mailServer.secrets(t)
	require.Len(t, secrets, 2)
	assert.NotEqual(t, secrets[0], secrets[1], "the new worker mailed the stopped worker's link")
	assert.Len(t, resetLinkRows(t, deployment), 2)
	assert.Equal(t, 2, accountLinkCount(t, deployment))
	assert.Equal(t, 1, clientRequestCount(t, deployment))
	assert.Contains(t, next.Logs(), "outcome=sent")
	assert.NotContains(t, worker.Logs(), "password reset link failed")
}

// A reset link job an older build left behind ends on this build: one it
// only queued is sent, and one whose send it recorded ends without a second
// mail.
func TestPasswordResetLinkOlderBuild(t *testing.T) {
	t.Parallel()

	t.Run("queued", func(t *testing.T) {
		t.Parallel()

		// Given the attempt row a request saved, and its job as an older
		// build queued it and never took it.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := useMailServer(t, api, deployment.Admin(t))
		requireMemberID(t, deployment, 2)
		var attempt int64
		require.NoError(t, deployment.DB.QueryRow(t.Context(),
			"INSERT INTO password_reset_attempts (client_prefix, created_at) VALUES ($1, $2) RETURNING id",
			otherClient, deployment.Clock.Now().Add(-time.Minute)).Scan(&attempt))
		dbosutiltest.LeaveOlderRun(t, api.Config.Database, dbosutiltest.OlderRun{
			Queue:    "amplop.email",
			Workflow: "amplop.password-reset-link",
			Input:    map[string]any{"AttemptID": attempt, "UserID": 2},
			Portable: true,
		})

		// When this build's worker starts.
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		// A run still unfinished here means this build's worker did not take
		// or end it: the queue's name, the workflow's name or the application
		// version no longer matches what the older build saved.
		deployment.WaitForJobs(t)

		// Then the member gets a link that works, and the request's own
		// attempt row counts it.
		assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, "amplop.password-reset-link").Status)
		require.Len(t, mailServer.Messages(), 1, "no link was mailed: the saved input's UserID no longer reads back")
		assert.Equal(t, servertest.MemberEmail, mailServer.Messages()[0].To, "the link went to another account than the saved input names")
		links := resetLinkRows(t, deployment)
		require.Len(t, links, 1)
		ids, attempts := resetAttemptRows(t, deployment)
		require.Equal(t, []int64{attempt}, ids, "the link was counted on a row of its own: the saved input's AttemptID no longer reads back")
		member := int64(2)
		assert.Equal(t, &member, attempts[0].UserID, "the request's attempt row does not name the account")
		assert.Equal(t, &links[0].CreatedAt, attempts[0].LinkedAt, "the request's attempt row does not hold the link's time")
		assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=INFO msg="password reset link" attempt_id=%d user_id=2 outcome=sent`, attempt),
			"the job's line does not hold the saved input's IDs and a sent outcome")
		status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, linkSecret(t, mailServer.Messages()[0], resetPasswordPath), servertest.MemberEmail, chosenPassword))
		assert.Equal(t, http.StatusOK, status, "the mailed link does not work: %s", body)
		deployment.WaitForJobs(t)
	})

	// A row for each outcome the job returns that is no failure, as its step
	// records it. An older build recorded one text for no account, an account
	// that may not reset, and one over its limits; a run it left with that
	// text ends the same way, but logs a warning, as Outcome.Failed does not
	// know the text.
	for _, c := range []struct{ name, result, outcome string }{
		{"step recorded: sent", "sent", `outcome=sent`},
		{
			"step recorded: no account", "skipped: no account has the email",
			`outcome="skipped: no account has the email"`,
		},
		{
			"step recorded: account gone", "skipped: the user is gone or deactivated",
			`outcome="skipped: the user is gone or deactivated"`,
		},
		{
			"step recorded: email not verified", "skipped: the account's email is not verified",
			`outcome="skipped: the account's email is not verified"`,
		},
		{
			"step recorded: over its limits", "skipped: the account is over its limits",
			`outcome="skipped: the account is over its limits"`,
		},
		{
			"step recorded: link invalid", "skipped: the link stopped working before the next try",
			`outcome="skipped: the link stopped working before the next try"`,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a link job whose send was recorded, stopped before the run
			// ended.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			dbosutiltest.LeaveOlderRun(t, api.Config.Database, dbosutiltest.OlderRun{
				Queue:    "amplop.email",
				Workflow: "amplop.password-reset-link",
				Input:    map[string]any{"AttemptID": 41, "UserID": 2},
				Worker:   "worker",
				Steps:    []dbosutiltest.OlderStep{{Name: "send link", Result: c.result}},
				Portable: true,
			})

			// When this build's worker starts.
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			// A run still unfinished here means what it does for a queued one.
			deployment.WaitForJobs(t)

			// Then the run ends in success, mails nothing, and logs the
			// input's IDs and the recorded outcome.
			assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, "amplop.password-reset-link").Status,
				"this build cannot end the run: the step's name or its result's form changed")
			assert.Empty(t, mailServer.Messages(), "a recorded send was sent again")
			assert.Contains(t, deployment.Logs(), `level=INFO msg="password reset link" attempt_id=41 user_id=2 `+c.outcome,
				"the job's line does not hold the saved input's IDs, or the recorded outcome no longer reads as this build's")
		})
	}
}
