package apitests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/http/httptrace"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
	"amplop/internal/server/servertest"
	"amplop/internal/util/sensitive"
)

// changedMailServer is an amplop whose administrator's session saved a mail
// server the operator does not know, over the operator's own.
type changedMailServer struct {
	deployment *servertest.Deployment
	api        *servertest.Copy
	unknown    *smtptest.Server // in force, tested, and signed in to
	settings   map[string]any   // that reach unknown
	session    *http.Client     // the one that saved them
}

// changeMailServer returns a [changedMailServer] on a deployment of the test's
// own, whose administrator and member have a verified email. The change notice
// of the save has ended.
func changeMailServer(t *testing.T) *changedMailServer {
	t.Helper()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	s := &changedMailServer{
		deployment: deployment,
		api:        deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All}),
		unknown:    &smtptest.Server{Security: systememail.SecuritySTARTTLS},
		session:    deployment.Admin(t),
	}
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = $1", deployment.Clock.Now())
	require.NoError(t, err)
	useMailServer(t, s.api, s.session)
	s.settings = signInSettings(s.unknown.Start(t))
	status, body := saveSystemEmail(t, s.api, s.session, s.settings)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	markTested(t, deployment)
	deployment.WaitForJobs(t)
	return s
}

// resetSecret asks for a reset link for email and returns the secret unknown
// got.
func (s *changedMailServer) resetSecret(t *testing.T, email string) string {
	t.Helper()
	before := len(s.unknown.Messages())
	askResetLink(t, s.deployment, s.api, email)
	s.deployment.WaitForJobs(t)
	messages := s.unknown.Messages()
	require.Len(t, messages, before+1)
	return linkSecret(t, messages[before], resetPasswordPath)
}

// savedSettings returns how many system email settings are saved.
func (s *changedMailServer) savedSettings(t *testing.T) int {
	t.Helper()
	return savedRows(t, s.deployment, "SELECT count(*) FROM system_email")
}

// removedEvent is one removal of the settings in the audit log.
type removedEvent struct {
	At            time.Time
	Actor, Target *int64
}

// removedEvents returns each removal the audit log holds.
func removedEvents(t *testing.T, deployment *servertest.Deployment) []removedEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT occurred_at AT TIME ZONE 'UTC', actor_user_id, target_user_id FROM audit_events WHERE action = 'system-email-removed'")
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[removedEvent])
	require.NoError(t, err)
	return events
}

// recover-admin --remove-system-email also removes the system email settings
// and prints them without the password. From then on no email leaves through
// them, neither a reset link nor the recovery's notice, and every reset link
// sent before is dead, another account's too.
func TestRecoverAdminRemovingSystemEmail(t *testing.T) {
	t.Parallel()

	// Given a mail server the operator does not know, which got a reset link
	// for the administrator and one for the member.
	s := changeMailServer(t)
	adminSecret, memberSecret := s.resetSecret(t, servertest.AdminEmail), s.resetSecret(t, servertest.MemberEmail)
	sent := len(s.unknown.Messages())

	// When the operator recovers the administrator with the option.
	output, err := s.deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, recoveryPassword+"\n")

	// Then the summary holds the settings, all but the password.
	require.NoError(t, err)
	assert.Equal(t, recoverySummary+fmt.Sprintf(
		"The system email settings are removed, so amplop sends no email, also none about this recovery, until you save them again in Settings, System email. They were: host %q, port %d, security starttls, username %q, From address %q, From name %q.\n",
		s.settings["host"], s.settings["port"], smtptest.Username, "amplop@example.com", "amplop"), output)
	assert.NotContains(t, output, smtptest.Password)

	// And that mail server gets nothing more, though new links are asked for,
	// and the links it has are dead.
	askResetLink(t, s.deployment, s.api, servertest.AdminEmail)
	askResetLink(t, s.deployment, s.api, servertest.MemberEmail)
	s.deployment.WaitForJobs(t)
	assert.Len(t, s.unknown.Messages(), sent)
	for email, secret := range map[string]string{servertest.AdminEmail: adminSecret, servertest.MemberEmail: memberSecret} {
		status, body := sendRequest(t, servertest.NewClient(t), resetCompletion(t, s.api, secret, email, chosenPassword))
		assert.Equal(t, http.StatusNotFound, status, "the link for %s: %s", email, body)
	}

	// And the audit log has the removal at the deployment's time, of no account
	// and by no member, and the administrator signs in and reads no settings.
	assert.Equal(t, []removedEvent{{At: s.deployment.Clock.Now().UTC()}}, removedEvents(t, s.deployment))
	operator := servertest.NewClient(t)
	status, body := postSignIn(t, s.api, operator, servertest.AdminEmail, recoveryPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.Nil(t, readSystemEmail(t, s.api, operator))
}

// Without the option recover-admin leaves the settings, and the last line of
// its summary names the mail server and the username.
func TestRecoverAdminKeepsSystemEmail(t *testing.T) {
	t.Parallel()

	// Given
	s := changeMailServer(t)

	// When
	output, err := s.deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")

	// Then
	require.NoError(t, err)
	assert.Equal(t, recoverySummary+noticeWillGo+fmt.Sprintf(
		"amplop sends its emails, password reset links among them, through %q as %q. If this is not your mail server and your account there, run this command again with --remove-system-email.\n",
		s.settings["host"], smtptest.Username), output)
	assert.Equal(t, 1, s.savedSettings(t))
	assert.Empty(t, removedEvents(t, s.deployment))
}

// recover-admin with the option starts the count of test messages again, since
// the administrator must test the settings they put back. Without it the count
// stays.
func TestRecoverAdminTestMessageCount(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		recover func(*servertest.Deployment, testing.TB, string, string) (string, error)
		counted int
	}{
		{"with the option: started again", (*servertest.Deployment).RecoverAdminRemovingSystemEmail, 0},
		{"without it: kept", (*servertest.Deployment).RecoverAdmin, testMessages},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given as many test messages as the limit takes, which another
			// administrator sent.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			useMailServer(t, api, deployment.Admin(t))
			insertUser(t, deployment, secondAdminEmail, "admin")
			saveTestMessages(t, deployment, secondAdminEmail, testMessages, deployment.Clock.Now())

			// When
			_, err := c.recover(deployment, t, servertest.AdminEmail, recoveryPassword+"\n")

			// Then
			require.NoError(t, err)
			assert.Equal(t, c.counted, countAttempts(t, deployment, testMessageAttempts))
		})
	}
}

// With no settings saved, the option recovers the administrator, says that
// nobody is emailed about it, and the audit log has no removal.
func TestRecoverAdminNoSystemEmail(t *testing.T) {
	t.Parallel()

	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})

	// When
	output, err := deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, recoveryPassword+"\n")

	// Then
	require.NoError(t, err)
	assert.Equal(t, recoverySummary+"No system email settings are saved, so amplop sends no email, also none about this recovery, until you save them in Settings, System email.\n", output)
	recoveryEvent(t, deployment, adminID(t, deployment))
	assert.Empty(t, removedEvents(t, deployment))
}

// The option takes no password someone else may know: the account's current one
// is refused, and nothing changes. The plain command takes it.
func TestRecoverAdminCurrentPassword(t *testing.T) {
	t.Parallel()

	t.Run("refused with the option", func(t *testing.T) {
		t.Parallel()

		// Given
		s := changeMailServer(t)

		// When
		output, err := s.deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, servertest.AdminPassword+"\n")

		// Then
		require.EqualError(t, err, "this is the account's current password; choose another, nothing changed")
		assert.Empty(t, output)
		assert.Equal(t, 1, s.savedSettings(t))
		assert.Zero(t, savedRows(t, s.deployment, "SELECT count(*) FROM audit_events WHERE action IN ('admin-recovered', 'system-email-removed')"))
	})

	t.Run("refused when it cannot be checked", func(t *testing.T) {
		t.Parallel()

		// Given
		deployment := servertest.NewDeployment(t, servertest.Options{})
		_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET password_hash = 'unreadable' WHERE email = $1", servertest.AdminEmail)
		require.NoError(t, err)

		// When
		_, err = deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, recoveryPassword+"\n")

		// Then
		require.EqualError(t, err, "administrator recovery failed; success is unconfirmed")
		assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM audit_events WHERE action = 'admin-recovered'"))
	})

	t.Run("taken without the option", func(t *testing.T) {
		t.Parallel()

		// Given
		deployment := servertest.NewDeployment(t, servertest.Options{})

		// When
		_, err := deployment.RecoverAdmin(t, servertest.AdminEmail, servertest.AdminPassword+"\n")

		// Then
		require.NoError(t, err)
		recoveryEvent(t, deployment, adminID(t, deployment))
	})
}

// On a terminal the question names the mail server, and the username when there
// is one, both quoted with hidden characters escaped. Without the option it
// says what to do when they are not the operator's, and with it what the
// removal means.
func TestRecoverAdminQuestion(t *testing.T) {
	t.Parallel()
	const (
		effects = `Recover administrator "` + servertest.AdminEmail + `". This replaces the password, removes TOTP and backup codes, ends all sessions, sign-in challenges and password reset links, and clears failed attempts.`
		removal = " It also removes the system email settings"
		silence = ", so amplop sends no email until you save them again."
		ask     = "\nContinue? [y/N] "
	)
	plain := map[string]any{"host": "smtp.example.com", "port": 25, "security": "none", "fromAddress": "amplop@example.com", "fromName": "amplop"}
	// U+202E, which a host may hold, reverses the text after it.
	signedIn := map[string]any{
		"host": "smtp.example.com\u202e", "port": 587, "security": "starttls", "username": `mailer"@example.com`, "password": "a mail password",
		"fromAddress": "amplop@example.com", "fromName": "amplop",
	}
	for _, c := range []struct {
		name     string
		settings map[string]any
		options  server.RecoveryOptions
		want     string
	}{
		{"no settings", nil, server.RecoveryOptions{}, effects + ask},
		{"no settings, with the option", nil, server.RecoveryOptions{RemoveSystemEmail: true}, effects + removal + silence + ask},
		{"no username", plain, server.RecoveryOptions{}, effects +
			"\n" + `amplop sends its emails, password reset links among them, through "smtp.example.com". If this is not your mail server, answer n and run this command with --remove-system-email.` + ask},
		{"username", signedIn, server.RecoveryOptions{}, effects +
			"\n" + `amplop sends its emails, password reset links among them, through "smtp.example.com\u202e" as "mailer\"@example.com". If this is not your mail server and your account there, answer n and run this command with --remove-system-email.` + ask},
		{"username, with the option", signedIn, server.RecoveryOptions{RemoveSystemEmail: true}, effects + removal +
			`, which send through "smtp.example.com\u202e" as "mailer\"@example.com"` + silence + ask},
		{"no username, with the option", plain, server.RecoveryOptions{RemoveSystemEmail: true}, effects + removal +
			`, which send through "smtp.example.com"` + silence + ask},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			saved := 0
			if c.settings != nil {
				status, body := saveSystemEmail(t, deployment.StartCopy(t, servertest.CopyOptions{}), deployment.Admin(t), c.settings)
				require.Equal(t, http.StatusOK, status, "body: %s", body)
				saved = 1
			}
			readPassword := func() (sensitive.Text, error) { return sensitive.NewText(recoveryPassword), nil }
			var output bytes.Buffer

			// When the operator reads the question and answers n.
			err := server.RecoverAdmin(t.Context(), deploymentSettings(deployment), servertest.AdminEmail, c.options, strings.NewReader("n\n"), &output, readPassword, deployment.Clock.Now)

			// Then nothing changed.
			require.EqualError(t, err, "recovery cancelled; nothing changed")
			assert.Equal(t, "New password: \nRepeat password: \n"+c.want, output.String())
			assert.Equal(t, saved, savedRows(t, deployment, "SELECT count(*) FROM system_email"))
			assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM audit_events WHERE action = 'admin-recovered'"))
		})
	}
}

// On a terminal the question already named the mail server, so the summary does
// not name it again.
func TestRecoverAdminTerminalSummary(t *testing.T) {
	t.Parallel()

	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	useMailServer(t, deployment.StartCopy(t, servertest.CopyOptions{}), deployment.Admin(t))
	markTested(t, deployment)
	readPassword := func() (sensitive.Text, error) { return sensitive.NewText(recoveryPassword), nil }
	var output bytes.Buffer

	// When
	err := server.RecoverAdmin(t.Context(), deploymentSettings(deployment), servertest.AdminEmail, server.RecoveryOptions{}, strings.NewReader("y\n"), &output, readPassword, deployment.Clock.Now)

	// Then
	require.NoError(t, err)
	_, summary, asked := strings.Cut(output.String(), "Continue? [y/N] ")
	require.True(t, asked)
	assert.Equal(t, recoverySummary+noticeWillGo, summary)
}

// savedAnswer is how the API answered a save the test ran beside a recovery.
type savedAnswer struct {
	status int
	body   []byte
	err    error
}

// startSave sends s's settings with password from the session in two halves,
// and returns once api has let the request in and has the first. The answer
// comes on answered after the test calls finish.
func (s *changedMailServer) startSave(t *testing.T, password string) (finish func(), answered <-chan savedAnswer) {
	t.Helper()
	body := maps.Clone(s.settings)
	body["currentPassword"] = password
	payload, err := json.Marshal(body)
	require.NoError(t, err)
	reader, writer := io.Pipe()
	t.Cleanup(func() { writer.Close() })
	letIn := make(chan struct{}, 1)
	// amplop answers "100 Continue" when it first reads the body, after it
	// checked the session: Go's net/http sends it then (server.go,
	// expectContinueReader).
	ctx := httptrace.WithClientTrace(t.Context(), &httptrace.ClientTrace{Got100Continue: func() { letIn <- struct{}{} }})
	request, err := http.NewRequestWithContext(ctx, http.MethodPut, s.api.URL.JoinPath("/api/v0/system-email").String(), reader)
	require.NoError(t, err)
	request.ContentLength = int64(len(payload))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Expect", "100-continue")

	answers := make(chan savedAnswer, 1)
	go func() {
		response, err := s.session.Do(request)
		if err != nil {
			answers <- savedAnswer{err: err}
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		answers <- savedAnswer{status: response.StatusCode, body: body, err: err}
	}()
	postgrestest.Receive(t, letIn, "the save was not let in")
	half := len(payload) / 2
	_, err = writer.Write(payload[:half])
	require.NoError(t, err)

	return func() {
		_, err := writer.Write(payload[half:])
		assert.NoError(t, err)
	}, answers
}

// A save from the recovered account that was let in before a recovery that
// removes the settings puts none back: it is refused, as its session ended with
// the recovery, or, when it comes first, the recovery removes what it saved.
func TestSystemEmailSaveDuringRemoval(t *testing.T) {
	t.Parallel()

	recoverRemoving := func(t *testing.T, s *changedMailServer) error {
		_, err := s.deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, recoveryPassword+"\n")
		return err
	}
	assertRefused := func(t *testing.T, s *changedMailServer, answer savedAnswer, saves int) {
		t.Helper()
		require.NoError(t, answer.err)
		assert.Equal(t, http.StatusUnauthorized, answer.status, "body: %s", answer.body)
		assert.Contains(t, string(answer.body), "/problems/unauthenticated")
		assert.Zero(t, s.savedSettings(t))
		assert.Equal(t, saves, savedRows(t, s.deployment, "SELECT count(*) FROM audit_events WHERE action = 'system-email-saved'"))
	}

	t.Run("body half sent", func(t *testing.T) {
		t.Parallel()

		// Given a save whose body is half sent, with the password that will be
		// right by the time amplop checks it: the old one would be refused
		// before the session is.
		s := changeMailServer(t)
		saves := savedRows(t, s.deployment, "SELECT count(*) FROM audit_events WHERE action = 'system-email-saved'")
		finish, answered := s.startSave(t, recoveryPassword)

		// When the recovery commits before the rest comes.
		require.NoError(t, recoverRemoving(t, s))
		finish()

		// Then
		assertRefused(t, s, postgrestest.Receive(t, answered), saves)
	})

	t.Run("waits for the recovery", func(t *testing.T) {
		t.Parallel()

		// Given a recovery that has the settings' lock and waits for the
		// administrator's row, and a save that waits for that lock.
		s := changeMailServer(t)
		saves := savedRows(t, s.deployment, "SELECT count(*) FROM audit_events WHERE action = 'system-email-saved'")
		finish, answered := s.startSave(t, servertest.AdminPassword)
		holder := takeLocks(t, s.deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.AdminEmail)
		recovered := make(chan error, 1)
		go func() { recovered <- recoverRemoving(t, s) }()
		postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop recover-admin", "the recovery did not wait for the account")
		finish()
		postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop all worker", "the save did not wait for the recovery")

		// When the recovery goes on.
		require.NoError(t, holder.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, recovered))

		// Then
		assertRefused(t, s, postgrestest.Receive(t, answered), saves)
	})

	t.Run("comes first", func(t *testing.T) {
		t.Parallel()

		// Given a save that has the settings' lock and waits for the audit log,
		// and a recovery that waits for that lock.
		s := changeMailServer(t)
		finish, answered := s.startSave(t, servertest.AdminPassword)
		holder := takeLocks(t, s.deployment, "LOCK TABLE audit_events IN EXCLUSIVE MODE")
		finish()
		postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop all worker", "the save did not wait for the audit log")
		recovered := make(chan error, 1)
		go func() { recovered <- recoverRemoving(t, s) }()
		postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop recover-admin", "the recovery did not wait for the save")

		// When the save goes on.
		require.NoError(t, holder.Rollback(t.Context()))
		answer := postgrestest.Receive(t, answered)
		require.NoError(t, postgrestest.Receive(t, recovered))

		// Then the save was taken, and nothing of it is left.
		require.NoError(t, answer.err)
		assert.Equal(t, http.StatusOK, answer.status, "body: %s", answer.body)
		assert.Zero(t, s.savedSettings(t))
	})
}

// A test message from the recovered account that waits for its turn while a
// recovery removes the settings is refused, as its session ended with the
// recovery, and does not count: the administrator's own tests have the whole
// limit.
func TestSystemEmailTestMessageDuringRemoval(t *testing.T) {
	t.Parallel()

	// Given a recovery that has the lock test messages are counted under and
	// waits for the administrator's row, and a test message that waits for that
	// lock.
	s := changeMailServer(t)
	holder := takeLocks(t, s.deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.AdminEmail)
	recovered := make(chan error, 1)
	go func() {
		_, err := s.deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, recoveryPassword+"\n")
		recovered <- err
	}()
	postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop recover-admin", "the recovery did not wait for the account")
	answered := sendAway(s.session, testMessageRequest(t, s.api, "kate@example.org"))
	postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop all worker", "the test message did not wait for the recovery")

	// When the recovery goes on.
	require.NoError(t, holder.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, recovered))
	got := postgrestest.Receive(t, answered)

	// Then
	require.NoError(t, got.err)
	require.Equal(t, http.StatusUnauthorized, got.status, "body: %s", got.body)
	typ, _ := problemOf(t, got.body)
	assert.Equal(t, "/api/v0/problems/unauthenticated", typ)
	assert.Zero(t, countAttempts(t, s.deployment, testMessageAttempts))
}

// A reset link asked for while a recovery that removes the settings has deleted
// every link, but not committed yet, is not sent through them: its job waits
// for the recovery, and then finds no settings.
func TestRecoverAdminResetLinkMeanwhile(t *testing.T) {
	t.Parallel()

	// Given a recovery that has deleted the links and waits for the audit log.
	s := changeMailServer(t)
	sent := len(s.unknown.Messages())
	holder := takeLocks(t, s.deployment, "LOCK TABLE audit_events IN EXCLUSIVE MODE")
	recovered := make(chan error, 1)
	go func() {
		_, err := s.deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, recoveryPassword+"\n")
		recovered <- err
	}()
	postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop recover-admin", "the recovery did not wait for the audit log")

	// When a link for the member is asked for, and its job runs into the
	// recovery before that commits.
	askResetLink(t, s.deployment, s.api, servertest.MemberEmail)
	postgrestest.WaitForLockBy(t, s.deployment.DB, "amplop all worker", "the link's job did not wait for the recovery")
	require.NoError(t, holder.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, recovered))
	s.deployment.WaitForJobs(t)

	// Then nobody got it.
	assert.Len(t, s.unknown.Messages(), sent)
}
