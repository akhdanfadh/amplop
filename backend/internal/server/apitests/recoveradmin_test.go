package apitests

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"mime"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// recoveryPassword is the password the operator gives recover-admin in
// these tests.
const recoveryPassword = "the operator's recovery password"

// recoveryNoticeWorkflow names the job a recovery saves.
const recoveryNoticeWorkflow = "amplop.recovery-notice"

// The summary recover-admin prints after a recovery, and the lines after it
// when the notice can go out and system email is saved.
const (
	recoverySummary = "Password replaced. Two-factor authentication and its backup codes are removed. Every session, unfinished sign-in and password reset link is ended.\n" +
		"Sign in with the new password. Two-factor authentication is off until you set it up again.\n"
	noticeWillGo = "Every active administrator will be emailed about this recovery once the worker runs.\n"
	// localMailServerLine names the mail server [useMailServer] saves.
	localMailServerLine = `amplop sends its emails, password reset links among them, through "127.0.0.1". If this is not your mail server, run this command again with --remove-system-email.` + "\n"
)

// recover-admin replaces an administrator's password and ends the old
// session, and the worker then tells the recovered administrator first,
// with the recovery's time, and every other active administrator after.
// An address typed with spaces and capitals finds its account. A second
// recovery with nothing left to clear works too.
func TestRecoverAdmin(t *testing.T) {
	t.Parallel()

	// Given an administrator signed in, two more administrators and a
	// deactivated one, and system email that passed a test.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	admin := deployment.Admin(t)
	recoveredID := adminID(t, deployment)
	secondID := insertUser(t, deployment, secondAdminEmail, "admin")
	goneID := insertUser(t, deployment, "gone@example.com", "admin")
	thirdID := insertUser(t, deployment, thirdAdminEmail, "admin")
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE id = $2", deployment.Clock.Now(), goneID)
	require.NoError(t, err)
	mailServer := useMailServer(t, api, admin)
	markTested(t, deployment)

	// When the operator recovers the template's administrator.
	output, err := deployment.RecoverAdmin(t, " \tADMIN@EXAMPLE.COM\t", recoveryPassword+"\n")

	// Then the summary says the notice will go out, the old session ends,
	// the new password signs in, to an account without two-factor, and the
	// audit row is at the deployment's time, with no actor.
	require.NoError(t, err)
	assert.Equal(t, recoverySummary+noticeWillGo+localMailServerLine, output)
	assert.NotContains(t, output, recoveryPassword)
	resp, err := admin.Get(api.URL.JoinPath("/api/v0/sessions/current").String())
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, readAnswer(t, resp).StatusCode, "the old session ended")
	signedIn := servertest.NewClient(t)
	status, body := postSignIn(t, api, signedIn, servertest.AdminEmail, recoveryPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	var current struct{ Data struct{ TOTPRequired bool } }
	getJSON(t, signedIn, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	assert.True(t, current.Data.TOTPRequired)
	recoveredAt := recoveryEvent(t, deployment, recoveredID)
	assert.Equal(t, deployment.Clock.Now().UTC(), recoveredAt)

	// And once the worker runs, the recovered administrator's own notice
	// states that time, the other administrators get an alert naming the
	// recovered account, oldest first, and the deactivated one gets nothing.
	deployment.WaitForJobs(t)
	first := mailServer.Messages()
	require.Equal(t, []string{servertest.AdminEmail, secondAdminEmail, thirdAdminEmail}, recipients(first))
	assertNotice(t, first[0], servertest.AdminEmail)
	assert.Contains(t, messageText(t, first[0]), recoveredAt.Format("2 January 2006 at 15:04 MST"))
	assertAlert(t, first[1], servertest.AdminEmail)
	assertAlert(t, first[2], servertest.AdminEmail)

	// When the second administrator, with nothing left to clear, is
	// recovered.
	_, err = deployment.RecoverAdmin(t, secondAdminEmail, recoveryPassword+"\n")

	// Then it works, and its notice goes out before the alerts, though the
	// list holds the template administrator first.
	require.NoError(t, err)
	deployment.WaitForJobs(t)
	all := mailServer.Messages()
	require.Equal(t, []string{secondAdminEmail, servertest.AdminEmail, thirdAdminEmail}, recipients(all[len(first):]))
	assertNotice(t, all[len(first)], secondAdminEmail)
	assertAlert(t, all[len(first)+1], secondAdminEmail)
	assertAlert(t, all[len(first)+2], secondAdminEmail)
	assert.NotContains(t, deployment.Logs(), fmt.Sprintf("user_id=%d outcome=", goneID), "the list leaves the deactivated administrator out")
	for _, sent := range []struct{ recovered, recipient int64 }{
		{recoveredID, recoveredID}, {recoveredID, secondID}, {recoveredID, thirdID},
		{secondID, secondID}, {secondID, recoveredID}, {secondID, thirdID},
	} {
		assert.Contains(t, deployment.Logs(), fmt.Sprintf(`level=INFO msg="recovery notice" recovered_id=%d user_id=%d outcome=sent`, sent.recovered, sent.recipient))
	}
}

// A recovery starts the two-factor offer of an administrator who had stopped
// it again.
func TestRecoverAdminStartsOffer(t *testing.T) {
	t.Parallel()
	// Given an administrator without two-factor who stopped the offer.
	deployment, api, admin := adminWithoutTOTP(t)
	stopOffer(t, api, admin)

	// When the operator recovers them.
	_, err := deployment.RecoverAdmin(t, firstAdminEmail, recoveryPassword+"\n")
	require.NoError(t, err)

	// Then they are offered setup once they sign in.
	client := servertest.NewClient(t)
	status, body := postSignIn(t, api, client, firstAdminEmail, recoveryPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assertTOTPStatus(t, api, client, totpStatusBody("off", 0, false))
}

// With system email that is not configured, or has not passed a test,
// recover-admin says so and the recovery stands, and the worker ends the
// notice without sending it, recording why.
func TestRecoverAdminEmailNotReady(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// configured saves system email on a test mail server, untested;
		// otherwise none is saved.
		configured    bool
		line, outcome string
	}{
		{"untested", true, "System email has not passed a test message; the administrators will be emailed only if one passes before the worker tries.\n" + localMailServerLine, "skipped: system email has not passed a test"},
		{"not configured", false, "System email is not configured; the administrators will be emailed only if it is set up and tested before the worker tries.\n", "skipped: system email is not configured"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			var mailServer *smtptest.Server
			if c.configured {
				mailServer = useMailServer(t, api, deployment.Admin(t))
			}

			output, err := deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")

			require.NoError(t, err)
			assert.Equal(t, recoverySummary+c.line, output)
			status, body := postSignIn(t, api, servertest.NewClient(t), servertest.AdminEmail, recoveryPassword)
			assert.Equal(t, http.StatusCreated, status, "body: %s", body)
			deployment.WaitForJobs(t)
			if mailServer != nil {
				assert.Empty(t, mailServer.Messages())
			}

			// The run records each administrator's outcome.
			handle, err := dbos.RetrieveWorkflow[[]struct {
				UserID  int64
				Outcome string
			}](deployment.Jobs(t), runStatus(t, deployment, recoveryNoticeWorkflow).ID)
			require.NoError(t, err)
			outcomes, err := handle.GetResult()
			require.NoError(t, err)
			require.Len(t, outcomes, 1)
			assert.Equal(t, adminID(t, deployment), outcomes[0].UserID)
			assert.Equal(t, c.outcome, outcomes[0].Outcome)
		})
	}
}

// A refused recovery says why, without the password, and changes nothing:
// the old password still signs in, and no audit event or notice is saved.
// An unknown database failure says only that success is unconfirmed, and
// a role taken away while recovery waits for the account is seen.
func TestRecoverAdminRefused(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name, email, password, oldPassword string
		// before changes the deployment before the recovery, e.g. to break
		// the database.
		before func(t *testing.T, deployment *servertest.Deployment)
		// during runs the recovery itself, e.g. while the test holds a lock.
		during func(t *testing.T, deployment *servertest.Deployment, run func() error) error
		want   string
	}{
		{name: "member", email: servertest.MemberEmail, oldPassword: servertest.MemberPassword, want: "recovery requires an administrator"},
		{name: "unknown address", email: "nobody@example.com", want: "user not found"},
		{name: "invalid address", email: "admin.example.com", want: "email address is not valid"},
		{name: "password too short", email: servertest.AdminEmail, password: "too short", oldPassword: servertest.AdminPassword, want: "password must contain 15 to 128 characters"},
		{
			name: "database failure", email: servertest.AdminEmail, oldPassword: servertest.AdminPassword,
			before: func(t *testing.T, deployment *servertest.Deployment) {
				_, err := deployment.DB.Exec(t.Context(), `
					CREATE FUNCTION refuse_password() RETURNS trigger LANGUAGE plpgsql AS
					$$ BEGIN RAISE EXCEPTION 'password write refused'; END $$;
					CREATE TRIGGER refuse_password BEFORE UPDATE OF password_hash ON users FOR EACH ROW EXECUTE FUNCTION refuse_password();`)
				require.NoError(t, err)
			},
			want: "administrator recovery failed; success is unconfirmed",
		},
		{
			name: "role taken away during the recovery", email: servertest.AdminEmail, oldPassword: servertest.AdminPassword,
			during: func(t *testing.T, deployment *servertest.Deployment, run func() error) error {
				holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.AdminEmail)
				done := make(chan error, 1)
				go func() { done <- run() }()
				postgrestest.WaitForLockBy(t, deployment.DB, "amplop recover-admin", "the recovery did not wait for the account")
				_, err := holder.Exec(t.Context(), "UPDATE users SET role = 'member' WHERE email = $1", servertest.AdminEmail)
				require.NoError(t, err)
				require.NoError(t, holder.Commit(t.Context()))
				return postgrestest.Receive(t, done, "the recovery did not end")
			},
			want: "recovery requires an administrator",
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			if c.before != nil {
				c.before(t, deployment)
			}
			password := recoveryPassword
			if c.password != "" {
				password = c.password
			}
			var output string
			run := func() (err error) {
				output, err = deployment.RecoverAdmin(t, c.email, password+"\n")
				return err
			}

			var err error
			if c.during != nil {
				err = c.during(t, deployment, run)
			} else {
				err = run()
			}

			require.EqualError(t, err, c.want)
			assert.NotContains(t, output, password)
			assert.NotContains(t, output, "Password replaced")
			if c.oldPassword != "" {
				status, body := postSignIn(t, api, servertest.NewClient(t), c.email, c.oldPassword)
				assert.Equal(t, http.StatusCreated, status, "the old password still signs in: %s", body)
			}
			assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM audit_events WHERE action = 'admin-recovered'"), "no audit event")
			assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM dbos.workflow_status WHERE name = '"+recoveryNoticeWorkflow+"'"), "no notice")
		})
	}
}

// When whether the notice can go out cannot be read, recover-admin says so
// and the recovery stands.
func TestRecoverAdminNoticeUnknown(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	// Without the option the recovery itself needs no system email settings: the
	// command only reads them, to name the mail server and to say whether the
	// administrators will be emailed.
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE system_email RENAME TO system_email_gone")
	require.NoError(t, err)

	output, err := deployment.RecoverAdmin(t, servertest.AdminEmail, recoveryPassword+"\n")

	require.NoError(t, err)
	assert.Equal(t, recoverySummary+"Could not check whether the administrators will be emailed.\n", output)
	status, body := postSignIn(t, api, servertest.NewClient(t), servertest.AdminEmail, recoveryPassword)
	assert.Equal(t, http.StatusCreated, status, "body: %s", body)
}

// On a database without the workflow tables, recover-admin asks for a
// migration and changes nothing.
func TestRecoverAdminNotMigrated(t *testing.T) {
	t.Parallel()

	// Given
	dbURL := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), dbURL)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), "DROP SCHEMA dbos CASCADE")
	require.NoError(t, err)
	var output bytes.Buffer

	// When
	err = server.RecoverAdmin(t.Context(), databaseAt(dbURL), servertest.AdminEmail, server.RecoveryOptions{}, strings.NewReader(recoveryPassword+"\n"), &output, nil, microtime.Now)

	// Then
	require.EqualError(t, err, "cannot open background work for recovery; run amplop migrate first")
	assert.Empty(t, output.String())
}

// On a terminal, recover-admin refuses an account it cannot recover before
// it asks for a password.
func TestRecoverAdminRefusedFirst(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	for _, c := range []struct{ name, email, want string }{
		{"member", servertest.MemberEmail, "recovery requires an administrator"},
		{"unknown address", "nobody@example.com", "user not found"},
		{"invalid address", "admin.example.com", "email address is not valid"},
	} {
		t.Run(c.name, func(t *testing.T) {
			readPassword := func() (sensitive.Text, error) {
				t.Error("recover-admin asked for a password")
				return sensitive.Text{}, errors.New("no password")
			}
			var output bytes.Buffer

			err := server.RecoverAdmin(t.Context(), deploymentSettings(deployment), c.email, server.RecoveryOptions{}, strings.NewReader(""), &output, readPassword, deployment.Clock.Now)

			require.EqualError(t, err, c.want)
			assert.Empty(t, output.String())
		})
	}
}

// An account that is no administrator any more once the operator has answered
// is refused, and nothing changes.
func TestRecoverAdminDemotedMeanwhile(t *testing.T) {
	t.Parallel()

	// Given an administrator whose role goes while the operator types.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	readPassword := func() (sensitive.Text, error) {
		_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET role = 'member' WHERE email = $1", servertest.AdminEmail)
		return sensitive.NewText(recoveryPassword), err
	}

	// When
	err := server.RecoverAdmin(t.Context(), deploymentSettings(deployment), servertest.AdminEmail, server.RecoveryOptions{}, strings.NewReader("y\n"), io.Discard, readPassword, deployment.Clock.Now)

	// Then
	require.EqualError(t, err, "recovery requires an administrator")
	assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM audit_events WHERE action = 'admin-recovered'"))
}

// On a terminal, recover-admin asks twice for the password and then names
// the account as saved, and declining changes nothing.
func TestRecoverAdminDeclined(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	readPassword := func() (sensitive.Text, error) { return sensitive.NewText(recoveryPassword), nil }
	var output bytes.Buffer

	err := server.RecoverAdmin(t.Context(), deploymentSettings(deployment), " \tADMIN@EXAMPLE.COM\t", server.RecoveryOptions{}, strings.NewReader("n\n"), &output, readPassword, deployment.Clock.Now)

	require.EqualError(t, err, "recovery cancelled; nothing changed")
	assert.Contains(t, output.String(), `Recover administrator "`+servertest.AdminEmail+`".`)
	assert.NotContains(t, output.String(), recoveryPassword)
	status, body := postSignIn(t, api, servertest.NewClient(t), servertest.AdminEmail, servertest.AdminPassword)
	assert.Equal(t, http.StatusCreated, status, "the old password still signs in: %s", body)
}

// An interrupt while recover-admin waits on the terminal answers at once
// that success is unconfirmed, without waiting for the read.
func TestRecoverAdminInterrupted(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	ctx, cancel := context.WithCancel(t.Context())
	reading, release := make(chan struct{}, 1), make(chan struct{})
	t.Cleanup(func() { close(release) })
	readPassword := func() (sensitive.Text, error) {
		reading <- struct{}{}
		<-release
		return sensitive.Text{}, errors.New("read stopped")
	}
	done := make(chan error, 1)

	go func() {
		done <- server.RecoverAdmin(ctx, deploymentSettings(deployment), servertest.AdminEmail, server.RecoveryOptions{}, strings.NewReader(""), io.Discard, readPassword, deployment.Clock.Now)
	}()
	postgrestest.Receive(t, reading, "recover-admin never asked for the password")
	cancel()

	err := postgrestest.Receive(t, done, "recover-admin waited for the read")
	require.EqualError(t, err, "recovery interrupted; success is unconfirmed")
}

// deploymentSettings returns amplop's settings for deployment's database.
func deploymentSettings(deployment *servertest.Deployment) postgres.Settings {
	return databaseAt(deployment.DB.Config().ConnString())
}

// databaseAt returns amplop's settings for the test database at dbURL, its
// password apart from the address, as the kit builds them.
func databaseAt(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// recoveryEvent returns the time of the one recovery of the account with
// id the audit log holds, which has no actor.
func recoveryEvent(t *testing.T, deployment *servertest.Deployment, id int64) time.Time {
	t.Helper()
	var at time.Time
	var actor *int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT occurred_at, actor_user_id FROM audit_events WHERE action = 'admin-recovered' AND target_user_id = $1", id).Scan(&at, &actor))
	assert.Nil(t, actor, "the host operator is no member")
	return at.UTC()
}

// assertNotice checks that message is the recovered administrator's own
// notice about the account with email.
func assertNotice(t *testing.T, message smtptest.Message, email string) {
	t.Helper()
	assert.Equal(t, "Your amplop administrator account was recovered", messageSubject(t, message))
	assert.Contains(t, messageText(t, message), "used host recovery on your administrator account, "+email+".")
}

// assertAlert checks that message is another administrator's alert about
// the recovery of the account with email.
func assertAlert(t *testing.T, message smtptest.Message, email string) {
	t.Helper()
	assert.Equal(t, "An amplop administrator account was recovered", messageSubject(t, message))
	assert.Contains(t, messageText(t, message), "used host recovery on the administrator account "+email+".")
}

// messageSubject returns message's decoded subject.
func messageSubject(t *testing.T, message smtptest.Message) string {
	t.Helper()
	parsed, err := mail.ReadMessage(bytes.NewReader(message.Data))
	require.NoError(t, err)
	subject, err := new(mime.WordDecoder).DecodeHeader(parsed.Header.Get("Subject"))
	require.NoError(t, err)
	return subject
}

// recipients returns the recipient of each message, in order.
func recipients(messages []smtptest.Message) []string {
	to := []string{}
	for _, message := range messages {
		to = append(to, message.To)
	}
	return to
}

// messageText returns message's decoded text body.
func messageText(t *testing.T, message smtptest.Message) string {
	t.Helper()
	parsed, err := mail.ReadMessage(bytes.NewReader(message.Data))
	require.NoError(t, err)
	body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
	require.NoError(t, err)
	return string(body)
}

// savedRows returns the count the query countQuery reads.
func savedRows(t *testing.T, deployment *servertest.Deployment, countQuery string) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), countQuery).Scan(&count))
	return count
}
