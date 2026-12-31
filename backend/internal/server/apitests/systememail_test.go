package apitests

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/mail"
	"net/textproto"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// Saving the system email settings records an audit event at the
// deployment clock's time.
func TestSystemEmailSaveAudited(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.Clock.Advance(30 * time.Minute)

	useMailServer(t, api, deployment.Admin(t))

	var occurred time.Time
	err := deployment.DB.QueryRow(t.Context(), "SELECT occurred_at FROM audit_events WHERE action = 'system-email-saved' ORDER BY id DESC LIMIT 1").Scan(&occurred)
	require.NoError(t, err)
	assert.Equal(t, deployment.Clock.Now(), occurred.UTC())
}

// The test message is dated by the deployment's clock.
func TestSystemEmailTestMessageDate(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	deployment.Clock.Advance(30 * time.Minute)
	mailServer := useMailServer(t, api, admin)

	resp := post(t, admin, api.URL.JoinPath("/api/v0/system-email/test-message").String(), `{"recipient":"kate@example.org"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, mailServer.Messages(), 1)
	message, err := mail.ReadMessage(bytes.NewReader(mailServer.Messages()[0].Data))
	require.NoError(t, err)
	date, err := message.Header.Date()
	require.NoError(t, err)
	// A Date header has whole seconds (RFC 5322, section 3.3).
	assert.Equal(t, deployment.Clock.Now().Truncate(time.Second), date.UTC())
}

// With nothing saved, the settings read as absent and a test message is
// refused as not configured, writing nothing.
func TestSystemEmailNotConfigured(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)

	status, read := sendRequest(t, admin, systemEmailRequest(t, api, http.MethodGet, "", nil))
	testStatus, test := sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))

	require.Equal(t, http.StatusOK, status, "body: %s", read)
	assert.JSONEq(t, `{"data":{}}`, string(read))
	require.Equal(t, http.StatusConflict, testStatus, "body: %s", test)
	var problem struct{ Type, Detail string }
	require.NoError(t, json.Unmarshal(test, &problem))
	assert.Equal(t, "/api/v0/problems/system-email-not-configured", problem.Type)
	assert.Equal(t, "Save the system email settings before sending a test message.", problem.Detail)
	assert.Nil(t, readSystemEmail(t, api, admin), "the test wrote no settings")
}

// A save answers the settings as saved: host and username without
// surrounding white space, the From address in lowercase, the password
// only as hasPassword, no tested time, when and from whose account they were
// saved, and, as they replaced none, no change to show. A read answers the
// same. The audit event names the administrator and no member, and the
// password is stored encrypted and never logged.
func TestSystemEmailSave(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	settings := signInSettings((&smtptest.Server{Security: systememail.SecuritySTARTTLS}).Start(t))
	port := settings["port"]
	settings["host"] = " 127.0.0.1\r\n"
	settings["username"] = " " + smtptest.Username + "\t"
	settings["fromAddress"] = " Amplop@Example.COM"

	status, saved := saveSystemEmail(t, api, admin, settings)

	require.Equal(t, http.StatusOK, status, "body: %s", saved)
	assert.JSONEq(t, fmt.Sprintf(`{"data":{"settings":{"host":"127.0.0.1","port":%d,"security":"starttls",`+
		`"username":"amplop@example.com","hasPassword":true,"fromAddress":"amplop@example.com","fromName":"amplop",`+
		`"testedAt":null,"savedAt":%q,"savedByEmail":%q,"changeShownUntil":null}}}`,
		port, deployment.Clock.Now().Format(time.RFC3339Nano), servertest.AdminEmail), string(saved))
	readStatus, read := sendRequest(t, admin, systemEmailRequest(t, api, http.MethodGet, "", nil))
	require.Equal(t, http.StatusOK, readStatus, "body: %s", read)
	assert.JSONEq(t, string(saved), string(read))
	var actor, target *int64
	err := deployment.DB.QueryRow(t.Context(), "SELECT actor_user_id, target_user_id FROM audit_events WHERE action = 'system-email-saved' ORDER BY id DESC LIMIT 1").Scan(&actor, &target)
	require.NoError(t, err)
	assert.Equal(t, new(adminID(t, deployment)), actor)
	assert.Nil(t, target)
	var ciphertext []byte
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT password_ciphertext FROM system_email").Scan(&ciphertext))
	assert.NotContains(t, string(ciphertext), smtptest.Password)
	assert.NotContains(t, deployment.Logs(), smtptest.Password)
}

// answeredSystemEmail returns the settings in body, which a save answered.
func answeredSystemEmail(t *testing.T, body []byte) systemEmailSettings {
	t.Helper()
	var answer struct {
		Data struct{ Settings systemEmailSettings }
	}
	require.NoError(t, json.Unmarshal(body, &answer))
	return answer.Data.Settings
}

// A save that replaces settings is shown to administrators until
// [systememail.ChangeShownLifetime] after it, and no longer from that moment.
func TestSystemEmailChangeShown(t *testing.T) {
	t.Parallel()
	// Given saved settings.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	replaceSystemEmail(t, deployment, api, noMailServer())
	deployment.Clock.Advance(time.Hour)

	// When a save replaces them, also with the same values.
	status, body := saveSystemEmail(t, api, admin, noMailServer())

	// Then its answer and each read before the end hold the end.
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	until := deployment.Clock.Now().Add(systememail.ChangeShownLifetime)
	assert.Equal(t, &until, answeredSystemEmail(t, body).ChangeShownUntil)
	// The read on the way keeps the session, which ends unused.
	deployment.Clock.Advance(24 * time.Hour)
	assert.Equal(t, &until, readSystemEmail(t, api, admin).ChangeShownUntil)
	deployment.Clock.Advance(until.Sub(deployment.Clock.Now()) - time.Second)
	assert.Equal(t, &until, readSystemEmail(t, api, admin).ChangeShownUntil)

	// And from the end on a read holds none.
	deployment.Clock.Advance(time.Second)
	assert.Nil(t, readSystemEmail(t, api, admin).ChangeShownUntil)
}

// A later save starts the time a change is shown again.
func TestSystemEmailChangeShownAgain(t *testing.T) {
	t.Parallel()
	// Given settings that replaced others a day ago.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	replaceSystemEmail(t, deployment, api, noMailServer())
	replaceSystemEmail(t, deployment, api, noMailServer())
	deployment.Clock.Advance(24 * time.Hour)

	// When
	status, body := saveSystemEmail(t, api, admin, noMailServer())

	// Then
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	until := deployment.Clock.Now().Add(systememail.ChangeShownLifetime)
	assert.Equal(t, &until, answeredSystemEmail(t, body).ChangeShownUntil)
}

// Settings saved after recover-admin removed the earlier ones replaced none,
// so there is no change to show.
func TestSystemEmailChangeAfterRemoval(t *testing.T) {
	t.Parallel()
	// Given settings that replaced others, removed since.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	replaceSystemEmail(t, deployment, api, noMailServer())
	replaceSystemEmail(t, deployment, api, noMailServer())
	_, err := deployment.RecoverAdminRemovingSystemEmail(t, servertest.AdminEmail, recoveryPassword+"\n")
	require.NoError(t, err)
	operator := servertest.NewClient(t)
	status, body := postSignIn(t, api, operator, servertest.AdminEmail, recoveryPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	require.Nil(t, readSystemEmail(t, api, operator))

	// When
	settings := noMailServer()
	settings["currentPassword"] = recoveryPassword
	status, body = saveSystemEmail(t, api, operator, settings)

	// Then
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.Nil(t, answeredSystemEmail(t, body).ChangeShownUntil)
}

// A test message greets the server by amplop's public name, signs in with
// the saved password, comes from the saved address and name, goes to the
// recipient in lowercase, and records its pass at the clock's time without
// an audit event.
func TestSystemEmailTestMessage(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
	status, body := saveSystemEmail(t, api, admin, signInSettings(mailServer.Start(t)))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	deployment.Clock.Advance(time.Minute)
	events := auditEventCount(t, deployment)

	status, body = sendRequest(t, admin, testMessageRequest(t, api, " Kate@Example.ORG"))

	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, `{"data":{"status":"accepted"}}`, string(body))
	require.Len(t, mailServer.Messages(), 1)
	sent := mailServer.Messages()[0]
	assert.Equal(t, servertest.PublicURL, "https://"+sent.Hello, "amplop greets the server by its public name")
	assert.Equal(t, smtptest.Username, sent.SignedIn)
	assert.Equal(t, "amplop@example.com", sent.From)
	assert.Equal(t, "kate@example.org", sent.To)
	message, err := mail.ReadMessage(bytes.NewReader(sent.Data))
	require.NoError(t, err)
	from, err := message.Header.AddressList("From")
	require.NoError(t, err)
	assert.Equal(t, []*mail.Address{{Name: "amplop", Address: "amplop@example.com"}}, from)
	assert.Equal(t, "Test message from amplop", message.Header.Get("Subject"))
	text := new(bytes.Buffer)
	_, err = text.ReadFrom(message.Body)
	require.NoError(t, err)
	assert.Contains(t, text.String(), "This is a test message from amplop.")
	settings := readSystemEmail(t, api, admin)
	require.NotNil(t, settings)
	require.NotNil(t, settings.TestedAt)
	assert.Equal(t, deployment.Clock.Now(), settings.TestedAt.UTC())
	assert.Equal(t, events, auditEventCount(t, deployment), "a test message is not audited")
}

// A save without a password, omitted, empty or null, keeps the saved one
// when the host, port, and username are unchanged, and clears the tested
// time.
func TestSystemEmailSaveKeepsPassword(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
	settings := signInSettings(mailServer.Start(t))
	cases := map[string]func(map[string]any){
		"omitted": func(s map[string]any) { delete(s, "password") },
		"empty":   func(s map[string]any) { s["password"] = "" },
		"null":    func(s map[string]any) { s["password"] = nil },
	}

	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			// Given saved settings that passed a test.
			status, body := saveSystemEmail(t, api, admin, settings)
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			sent := len(mailServer.Messages())

			// When they are saved again without the password, with another
			// From name.
			again := maps.Clone(settings)
			change(again)
			again["fromName"] = "amplop " + name
			status, body = saveSystemEmail(t, api, admin, again)

			// Then the password is kept and still signs in, and the save
			// needs a new test.
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			saved := readSystemEmail(t, api, admin)
			require.NotNil(t, saved)
			assert.True(t, saved.HasPassword)
			assert.Equal(t, "amplop "+name, saved.FromName)
			assert.Nil(t, saved.TestedAt)
			status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			assert.JSONEq(t, `{"data":{"status":"accepted"}}`, string(body))
			require.Len(t, mailServer.Messages(), sent+1)
			assert.Equal(t, smtptest.Username, mailServer.Messages()[sent].SignedIn)
		})
	}

	// A changed security mode keeps the password too: saved with TLS, then
	// back with STARTTLS, it still signs in.
	t.Run("new security", func(t *testing.T) {
		status, body := saveSystemEmail(t, api, admin, settings)
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		sent := len(mailServer.Messages())

		for _, security := range []string{"tls", "starttls"} {
			again := maps.Clone(settings)
			delete(again, "password")
			again["security"] = security
			status, body = saveSystemEmail(t, api, admin, again)
			require.Equal(t, http.StatusOK, status, "security %s, body: %s", security, body)
		}

		status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.JSONEq(t, `{"data":{"status":"accepted"}}`, string(body))
		require.Len(t, mailServer.Messages(), sent+1)
		assert.Equal(t, smtptest.Username, mailServer.Messages()[sent].SignedIn)
	})
}

// A save with a password replaces the saved one, also when the host, port,
// and username are unchanged: a wrong password saved first is refused at
// sign-in, with no password in the log, and the right one saved over it
// signs in.
func TestSystemEmailSaveReplacesPassword(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
	settings := signInSettings(mailServer.Start(t))
	wrong := maps.Clone(settings)
	wrong["password"] = "wrong " + smtptest.Password
	status, body := saveSystemEmail(t, api, admin, wrong)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	require.JSONEq(t, `{"data":{"status":"failed","reason":"auth"}}`, string(body))
	require.NotContains(t, deployment.Logs(), smtptest.Password)

	status, body = saveSystemEmail(t, api, admin, settings)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))

	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, `{"data":{"status":"accepted"}}`, string(body))
	require.Len(t, mailServer.Messages(), 1)
	assert.Equal(t, smtptest.Username, mailServer.Messages()[0].SignedIn)
}

// A username needs a password entered for this host, port, and username:
// a save without one is refused at the password, and changes nothing.
func TestSystemEmailSavePasswordRequired(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	server := (&smtptest.Server{Security: systememail.SecuritySTARTTLS}).Start(t)
	settings := signInSettings(server)
	withPassword := func(t *testing.T) {
		status, body := saveSystemEmail(t, api, admin, settings)
		require.Equal(t, http.StatusOK, status, "body: %s", body)
	}
	cases := []struct {
		name   string
		before func(*testing.T)
		change func(map[string]any)
	}{
		// It comes first: the rows share one deployment, and the later ones save.
		{"nothing saved", func(*testing.T) {}, func(map[string]any) {}},
		{"saved without a password", func(t *testing.T) {
			status, body := saveSystemEmail(t, api, admin, plainSettings(server))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
		}, func(map[string]any) {}},
		{"new host", withPassword, func(s map[string]any) { s["host"] = "localhost" }},
		{"new port", withPassword, func(s map[string]any) { s["port"] = s["port"].(int) + 1 }},
		{"new username", withPassword, func(s map[string]any) { s["username"] = "other@example.com" }},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			c.before(t)
			before := readSystemEmail(t, api, admin)
			events := auditEventCount(t, deployment)
			again := maps.Clone(settings)
			delete(again, "password")
			c.change(again)

			status, body := saveSystemEmail(t, api, admin, again)

			require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
			assert.Equal(t, []inputError{{"body.password", "Enter the password for this server and username."}}, inputErrors(t, body))
			assert.Equal(t, before, readSystemEmail(t, api, admin))
			assert.Equal(t, events, auditEventCount(t, deployment), "a refused save is not audited")
		})
	}
}

// A save without a username, or with a username of only spaces, signs in
// to nothing and drops the saved password.
func TestSystemEmailSaveWithoutSignIn(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	settings := signInSettings((&smtptest.Server{Security: systememail.SecuritySTARTTLS}).Start(t))
	cases := map[string]func(map[string]any){
		"no username":    func(map[string]any) {},
		"blank username": func(s map[string]any) { s["security"], s["username"] = "none", "   " },
	}

	for name, change := range cases {
		t.Run(name, func(t *testing.T) {
			status, body := saveSystemEmail(t, api, admin, settings)
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			plain := maps.Clone(settings)
			delete(plain, "username")
			delete(plain, "password")
			change(plain)

			status, body = saveSystemEmail(t, api, admin, plain)

			require.Equal(t, http.StatusOK, status, "body: %s", body)
			saved := readSystemEmail(t, api, admin)
			require.NotNil(t, saved)
			assert.Empty(t, saved.Username)
			assert.False(t, saved.HasPassword)
			var stored bool
			require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT password_key_id IS NOT NULL OR password_ciphertext IS NOT NULL FROM system_email").Scan(&stored))
			assert.False(t, stored, "the saved password is dropped")
		})
	}
}

// Each rule the service holds and the contract's schema lets through is
// refused at its field, and the refused save changes nothing.
func TestSystemEmailSaveRejected(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	settings := signInSettings((&smtptest.Server{Security: systememail.SecuritySTARTTLS}).Start(t))
	status, body := saveSystemEmail(t, api, admin, settings)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	before := readSystemEmail(t, api, admin)
	events := auditEventCount(t, deployment)
	cases := []struct {
		name   string
		change func(map[string]any)
		want   inputError
	}{
		{"username without TLS", func(s map[string]any) { s["security"] = "none" },
			inputError{"body.security", "Choose TLS or STARTTLS to sign in with a username."}},
		{"password without username", func(s map[string]any) { s["username"] = "" },
			inputError{"body.username", "Enter the username for this password."}},
		{"control in host", func(s map[string]any) { s["host"] = "smtp.example.com\r\nRCPT TO:<x@example.net>" },
			inputError{"body.host", "Enter a host name without control characters."}},
		{"control in username", func(s map[string]any) { s["username"] = "amplop\x00admin" },
			inputError{"body.username", "Enter a username without control characters."}},
		{"control in password", func(s map[string]any) { s["password"] = "app\x00password" },
			inputError{"body.password", "Enter a password of at most 255 bytes, without control characters."}},
		// 128 characters, within the schema's 255, and 256 bytes.
		{"password over 255 bytes", func(s map[string]any) { s["password"] = strings.Repeat("é", 128) },
			inputError{"body.password", "Enter a password of at most 255 bytes, without control characters."}},
		{"control in from name", func(s map[string]any) { s["fromName"] = "amplop\u0085" },
			inputError{"body.fromName", "Enter a name without control characters."}},
		{"hidden character in from address", func(s map[string]any) { s["fromAddress"] = "amplop​@example.com" },
			inputError{"body.fromAddress", "Enter an email address, like name@example.com."}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			refused := maps.Clone(settings)
			c.change(refused)

			status, body := saveSystemEmail(t, api, admin, refused)

			require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
			var problem struct{ Type string }
			require.NoError(t, json.Unmarshal(body, &problem))
			assert.Equal(t, "/api/v0/problems/validation-error", problem.Type)
			assert.Equal(t, []inputError{c.want}, inputErrors(t, body))
			assert.Equal(t, before, readSystemEmail(t, api, admin))
			assert.Equal(t, events, auditEventCount(t, deployment), "a refused save is not audited")
		})
	}
}

// A save asks for the administrator's password, and checks it before the
// service's own rules for the settings. A refused save changes nothing: not
// the settings, when and from whose account they were saved, and until when
// the change is shown, and it is not audited and emails nobody.
func TestSystemEmailSavePassword(t *testing.T) {
	t.Parallel()
	const missing = `{"type":"/api/v0/problems/validation-error","status":422,"title":"Invalid request","detail":"Correct the rejected request inputs.",
		"errors":[{"location":"body.currentPassword","message":"This field is required."}]}`
	const throttled = `{"type":"/api/v0/problems/sign-in-throttled","status":429,"title":"Too many attempts","detail":"Too many failed attempts."}`
	valid := noMailServer()
	valid["fromName"] = "amplop team"
	// A setting the service refuses, and the contract's schema lets through.
	unfit := maps.Clone(valid)
	unfit["username"] = "amplop@example.com"
	for _, c := range []struct {
		name     string
		settings map[string]any
		password any // nil: left out
		// failures is how many sign-ins failed before for the
		// administrator's email from this client.
		failures int
		// problem is the refusal, or empty where the save is taken.
		problem string
	}{
		{"right: saved", valid, servertest.AdminPassword, 0, ""},
		{"wrong: refused", valid, "a wrong password", 0, wrongPasswordProblem},
		{"left out: refused", valid, nil, 0, missing},
		{"empty: refused", valid, "", 0, wrongPasswordProblem},
		{"right, after too many failures: refused", valid, servertest.AdminPassword, pairFailures, throttled},
		{"wrong, with an unfit setting: the password is refused", unfit, "a wrong password", 0, wrongPasswordProblem},
		{"left out, with an unfit setting: the password is refused", unfit, nil, 0, missing},
		{"empty, with an unfit setting: the password is refused", unfit, "", 0, wrongPasswordProblem},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given settings that replaced others an hour ago and have passed a
			// test, a notice of that change which no worker has taken, and c's
			// failed sign-ins.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
			admin := deployment.Admin(t)
			replaceSystemEmail(t, deployment, api, noMailServer())
			replaceSystemEmail(t, deployment, api, noMailServer())
			markTested(t, deployment)
			deployment.Clock.Advance(time.Hour)
			saveSignInFailures(t, deployment, servertest.AdminEmail, visitorClient, c.failures, deployment.Clock.Now())
			before, events := readSystemEmail(t, api, admin), auditEventCount(t, deployment)
			require.NotNil(t, before.ChangeShownUntil)

			// When the administrator saves c's settings with c's password.
			body := maps.Clone(c.settings)
			if c.password != nil {
				body["currentPassword"] = c.password
			}
			got := answerOf(t, admin, systemEmailRequest(t, api, http.MethodPut, "", body))

			// Then the right password alone saves them.
			saves := 0
			if c.problem == "" {
				saves = 1
				require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
				assert.Equal(t, "amplop team", readSystemEmail(t, api, admin).FromName)
			} else {
				assertProblem(t, c.problem, got)
				assert.Equal(t, before, readSystemEmail(t, api, admin))
			}
			assert.Equal(t, events+saves, auditEventCount(t, deployment))
			assert.Equal(t, 1+saves, replacementCount(t, deployment))
			assert.Len(t, savedInputs(t, deployment, changeNoticeWorkflow), 1+saves)
		})
	}
}

// A test message the server refuses is a failed result with the step,
// clears the tested time, and logs a warning with the send's settings, the
// request's ID, and the start of the server's reply, the recipient's
// address in it replaced.
func TestSystemEmailTestMessageFailed(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	long := strings.Repeat("x", 1000)
	server := smtptest.Scripted(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		smtptest.Expect(conn, "EHLO")
		smtptest.Reply(conn, "250 localhost")
		smtptest.Expect(conn, "MAIL")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "RCPT")
		smtptest.Reply(conn, "550 5.1.1 <kate@example.org> unknown, "+long)
	})
	status, body := saveSystemEmail(t, api, admin, plainSettings(server))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	markTested(t, deployment)

	status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))

	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, `{"data":{"status":"failed","reason":"recipient"}}`, string(body))
	settings := readSystemEmail(t, api, admin)
	require.NotNil(t, settings)
	assert.Nil(t, settings.TestedAt)
	warning := sendWarning(t, deployment)
	assert.Contains(t, warning, fmt.Sprintf(`purpose="test message" reason=recipient host=127.0.0.1 port=%d security=none username="" `+
		`code="550 5.1.1" err="SMTP error 550: <[recipient]> unknown, xxx`, server.Port))
	assert.Contains(t, warning, "request_id=")
	assert.NotContains(t, warning, long, "a long reply is cut")
}

// A copy of amplop does not connect to a metadata service an administrator
// names as the mail server: the test message fails at connect, and the log
// names the refused address and the rule. Nothing answers there on most
// machines, so only the guard's line shows that nothing was tried.
func TestSystemEmailAddressRefused(t *testing.T) {
	t.Parallel()
	// Given a metadata service saved as the mail server.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	status, body := saveSystemEmail(t, api, admin, plainSettings(systememail.Server{Host: "169.254.169.254", Port: 25, Security: systememail.SecurityNone}))
	require.Equal(t, http.StatusOK, status, "body: %s", body)

	// When the administrator sends a test message.
	status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))

	// Then it failed at connect, and both lines name the refusal.
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, `{"data":{"status":"failed","reason":"connect"}}`, string(body))
	assert.Contains(t, deployment.Logs(), `level=WARN msg="outbound connection refused" addr=169.254.169.254:25 rule=floor request_id=`)
	assert.Contains(t, sendWarning(t, deployment), `err="dial tcp 169.254.169.254:25: address refused by the floor rule" request_id=`)
}

// A private message's failed send, here an email verification link, logs
// its warning without the server's reply, which can quote the message.
func TestSystemEmailSendPrivate(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	server := (&smtptest.Server{Security: systememail.SecurityNone, RejectRcpt: true}).Start(t)
	status, body := saveSystemEmail(t, api, admin, plainSettings(server))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE email = $1", servertest.MemberEmail)
	require.NoError(t, err)

	status, body = sendRequest(t, deployment.Member(t), systemEmailRequest(t, api, http.MethodPost, "/api/v0/account/email-verification", nil))

	require.Equal(t, http.StatusBadGateway, status, "body: %s", body)
	warning := sendWarning(t, deployment)
	assert.Contains(t, warning, fmt.Sprintf(`purpose="email verification" reason=recipient host=127.0.0.1 port=%d security=none username="" `+
		`code="550 5.1.1" err="the server's reply to a private message is withheld" request_id=`, server.Port))
	assert.NotContains(t, deployment.Logs(), "No such user")
}

// A connection that closes once the whole message was written, with no
// answer to it, fails at connect, and the message may have been accepted,
// so the warning says so.
func TestSystemEmailTestMessageUnconfirmed(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	server := smtptest.Scripted(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		smtptest.Expect(conn, "EHLO")
		smtptest.Reply(conn, "250 localhost")
		smtptest.Expect(conn, "MAIL")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "RCPT")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "DATA")
		smtptest.Reply(conn, "354 Go ahead")
		// Read the message to its final dot, then hang up unanswered.
		_, _ = conn.ReadDotBytes()
	})
	status, body := saveSystemEmail(t, api, admin, plainSettings(server))
	require.Equal(t, http.StatusOK, status, "body: %s", body)

	status, body = sendRequest(t, admin, testMessageRequest(t, api, "kate@example.org"))

	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, `{"data":{"status":"failed","reason":"connect"}}`, string(body))
	assert.Contains(t, sendWarning(t, deployment), fmt.Sprintf(`reason=connect host=127.0.0.1 port=%d security=none username="" unconfirmed=true err=`, server.Port))
}

// A saved password that no longer decrypts, under a key no longer listed or
// moved to another server, fails a test message as a server error, sends
// nothing, and clears the tested time.
func TestSystemEmailTestMessageUndecryptable(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
	settings := signInSettings(mailServer.Start(t))
	cases := map[string]string{
		"unknown key":             "UPDATE system_email SET password_key_id = '9'",
		"moved to another server": "UPDATE system_email SET host = 'localhost'",
	}

	for name, damage := range cases {
		t.Run(name, func(t *testing.T) {
			status, body := saveSystemEmail(t, api, admin, settings)
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			_, err := deployment.DB.Exec(t.Context(), damage)
			require.NoError(t, err)
			markTested(t, deployment)

			status, body = sendRequest(t, admin, servertest.ExpectStatus(testMessageRequest(t, api, "kate@example.org"), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.Empty(t, mailServer.Messages())
			saved := readSystemEmail(t, api, admin)
			require.NotNil(t, saved)
			assert.Nil(t, saved.TestedAt)
		})
	}
}

// A save while a test message is being sent replaced what was tested, so
// the test's result is answered but not recorded for the new settings.
func TestSystemEmailTestMessageSavedDuring(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	held := holdSend(t)
	server := smtptest.Scripted(t, func(conn *textproto.Conn) {
		smtptest.Reply(conn, "220 localhost")
		smtptest.Expect(conn, "EHLO")
		smtptest.Reply(conn, "250 localhost")
		smtptest.Expect(conn, "MAIL")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "RCPT")
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "DATA")
		held.wait()
		smtptest.Reply(conn, "354 Go ahead")
		if _, err := conn.ReadDotBytes(); err != nil {
			return
		}
		smtptest.Reply(conn, "250 OK")
		smtptest.Expect(conn, "QUIT")
		smtptest.Reply(conn, "221 Bye")
	})
	settings := plainSettings(server)
	status, body := saveSystemEmail(t, api, admin, settings)
	require.Equal(t, http.StatusOK, status, "body: %s", body)

	// Given a test message waiting for the server's answer to DATA.
	type result struct {
		status int
		body   []byte
		err    error
	}
	done := make(chan result, 1)
	request := testMessageRequest(t, api, "kate@example.org")
	go func() {
		resp, err := admin.Do(request)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer resp.Body.Close()
		got := new(bytes.Buffer)
		_, err = got.ReadFrom(resp.Body)
		done <- result{status: resp.StatusCode, body: got.Bytes(), err: err}
	}()
	postgrestest.Receive(t, held.arrived, "the test message did not reach DATA")

	// When the settings are saved again, and then the server accepts the
	// message.
	changed := maps.Clone(settings)
	changed["fromName"] = "Changed"
	status, body = saveSystemEmail(t, api, admin, changed)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	held.release()
	tested := postgrestest.Receive(t, done, "the test message did not end")

	// Then the test passed, and the new settings are still untested.
	require.NoError(t, tested.err)
	require.Equal(t, http.StatusOK, tested.status, "body: %s", tested.body)
	assert.JSONEq(t, `{"data":{"status":"accepted"}}`, string(tested.body))
	saved := readSystemEmail(t, api, admin)
	require.NotNil(t, saved)
	assert.Equal(t, "Changed", saved.FromName)
	assert.Nil(t, saved.TestedAt)
}

// A test message the server accepted, whose pass cannot be recorded, is a
// server error: the settings stay untested, and only the log names the cause.
func TestSystemEmailTestMessageNotRecorded(t *testing.T) {
	t.Parallel()

	// Given saved settings, and a database that then refuses every write of
	// them.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	_, err := deployment.DB.Exec(t.Context(), `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'tested time write refused'; END $$;
		CREATE TRIGGER refuse_write BEFORE UPDATE ON system_email FOR EACH ROW EXECUTE FUNCTION refuse_write()`)
	require.NoError(t, err)

	// When an administrator sends a test message.
	status, body := sendRequest(t, admin, servertest.ExpectStatus(testMessageRequest(t, api, "kate@example.org"), http.StatusInternalServerError))

	// Then the message went out, the answer is the fixed server error, and
	// the settings are untested.
	require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
	var problem struct{ Type, Detail string }
	require.NoError(t, json.Unmarshal(body, &problem))
	assert.Equal(t, "/api/v0/problems/internal-error", problem.Type)
	assert.Equal(t, "Something went wrong on our side.", problem.Detail)
	assert.Contains(t, deployment.Logs(), "tested time write refused")
	assert.Len(t, mailServer.Messages(), 1)
	settings := readSystemEmail(t, api, admin)
	require.NotNil(t, settings)
	assert.Nil(t, settings.TestedAt)
}

// Settings that cannot be read fail a test message as a server error, not as
// settings that are missing, and nothing is sent.
func TestSystemEmailTestMessageUnreadableSettings(t *testing.T) {
	t.Parallel()

	// Given saved settings, and a database that then cannot read them.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE system_email RENAME TO system_email_gone")
	require.NoError(t, err)

	// When an administrator sends a test message.
	status, body := sendRequest(t, admin, servertest.ExpectStatus(testMessageRequest(t, api, "kate@example.org"), http.StatusInternalServerError))

	// Then it is the fixed server error, nothing was sent, and the log names
	// the cause.
	require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
	var problem struct{ Type, Detail string }
	require.NoError(t, json.Unmarshal(body, &problem))
	assert.Equal(t, "/api/v0/problems/internal-error", problem.Type)
	assert.Equal(t, "Something went wrong on our side.", problem.Detail)
	assert.Empty(t, mailServer.Messages())
	assert.Contains(t, deployment.Logs(), `relation \"system_email\" does not exist`)
}

// A recipient the contract's format lets through but amplop's own check
// refuses, e.g. one with a zero-width space, is refused at its field,
// sends nothing, and leaves the tested time.
func TestSystemEmailTestMessageInvalidRecipient(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	tested := markTested(t, deployment)

	status, body := sendRequest(t, admin, testMessageRequest(t, api, "kate​@example.org"))

	require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
	assert.Equal(t, []inputError{{"body.recipient", "Enter an email address, like name@example.com."}}, inputErrors(t, body))
	assert.Empty(t, mailServer.Messages())
	settings := readSystemEmail(t, api, admin)
	require.NotNil(t, settings)
	require.NotNil(t, settings.TestedAt)
	assert.Equal(t, tested, settings.TestedAt.UTC())
}

// The test messages all administrators together may send.
const (
	testMessages      = 15 // in 15 minutes, systememail's shortTestMessageLimit
	dailyTestMessages = 30 // in 24 hours, systememail's longTestMessageLimit
)

// testMessageThrottledType is the problem type of a test message over a limit.
const testMessageThrottledType = "/api/v0/problems/test-message-throttled"

// A test message over the limit is refused with its reason, sends nothing, and
// leaves the tested time: it says nothing about the settings.
func TestSystemEmailTestMessageThrottled(t *testing.T) {
	t.Parallel()
	// Given tested settings, and as many test messages as the limit takes.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	tested := markTested(t, deployment)
	saveTestMessages(t, deployment, servertest.AdminEmail, testMessages, deployment.Clock.Now())

	// When one more is sent.
	got := answerOf(t, admin, testMessageRequest(t, api, "kate@example.org"))

	// Then
	assertProblem(t, `{"type":"/api/v0/problems/test-message-throttled","status":429,"title":"Too many test messages","detail":"Too many test messages were sent recently."}`, got)
	assert.Empty(t, mailServer.Messages())
	settings := readSystemEmail(t, api, admin)
	require.NotNil(t, settings)
	require.NotNil(t, settings.TestedAt)
	assert.Equal(t, tested, settings.TestedAt.UTC())
}

// Every test message amplop tries to send counts, also one the mail server
// refuses, for the administrator who sent it. One to a mistyped address does
// not count.
func TestSystemEmailTestMessageCounted(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		recipient string
		status    int
		counted   int
	}{
		{"refused by the mail server: counted", "kate@example.org", http.StatusOK, 1},
		{"mistyped address: not counted", "kate\u200b@example.org", http.StatusUnprocessableEntity, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a mail server that refuses every recipient.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			status, body := saveSystemEmail(t, api, admin, plainSettings((&smtptest.Server{Security: systememail.SecurityNone, RejectRcpt: true}).Start(t)))
			require.Equal(t, http.StatusOK, status, "body: %s", body)

			// When
			got := answerOf(t, admin, testMessageRequest(t, api, c.recipient))

			// Then
			require.Equal(t, c.status, got.status, "body: %s", got.body)
			assert.Equal(t, c.counted, accountAttempts(t, deployment, testMessageAttempts, adminID(t, deployment)))
		})
	}
}

// The limit is one for all administrators, as their test messages go through
// one mail account: what one sent counts for another.
func TestSystemEmailTestMessageLimitShared(t *testing.T) {
	t.Parallel()
	// Given a second administrator, and a first one who has sent as many as the
	// limit takes.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	second := deployment.Member(t)
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET role = 'admin' WHERE email = $1", servertest.MemberEmail)
	require.NoError(t, err)
	saveTestMessages(t, deployment, servertest.AdminEmail, testMessages, deployment.Clock.Now())

	// When the second one sends a test message.
	got := answerOf(t, second, testMessageRequest(t, api, "kate@example.org"))

	// Then
	require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
	assert.Empty(t, mailServer.Messages())
}

// A save leaves the count of test messages: the mail account's daily allowance
// is as used up after it as before.
func TestSystemEmailSaveKeepsTestMessageCount(t *testing.T) {
	t.Parallel()
	// Given as many test messages as the limit takes.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	useMailServer(t, api, admin)
	saveTestMessages(t, deployment, servertest.AdminEmail, testMessages, deployment.Clock.Now())

	// When the settings are saved again.
	useMailServer(t, api, admin)

	// Then
	assert.Equal(t, testMessages, countAttempts(t, deployment, testMessageAttempts))
}

// Of two test messages sent at once with one place left, one is sent.
func TestSystemEmailTestMessagesAtOnce(t *testing.T) {
	t.Parallel()
	// Given one place left, and two test messages that both wait to be counted.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := useMailServer(t, api, admin)
	saveTestMessages(t, deployment, servertest.AdminEmail, testMessages-1, deployment.Clock.Now())
	holder := takeLocks(t, deployment, lockTestMessages)
	var first, second awayAnswer
	firstSent := postgrestest.Blocked(t, deployment.DB, sendInto(&first, admin, testMessageRequest(t, api, "kate@example.org")), "the first did not wait")
	secondSent := postgrestest.Blocked(t, deployment.DB, sendInto(&second, admin, testMessageRequest(t, api, "kate@example.org")), "the second did not wait")

	// When both go on.
	require.NoError(t, holder.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, firstSent))
	require.NoError(t, postgrestest.Receive(t, secondSent))

	// Then
	assert.ElementsMatch(t, []int{http.StatusOK, http.StatusTooManyRequests}, []int{first.status, second.status})
	assert.Len(t, mailServer.Messages(), 1)
}

// A test message that waited to be counted counts from when its turn came: a
// place that freed meanwhile is its own.
func TestSystemEmailTestMessageWaited(t *testing.T) {
	t.Parallel()
	// Given as many test messages as the limit takes, and one more that waits to
	// be counted.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	useMailServer(t, api, admin)
	saveTestMessages(t, deployment, servertest.AdminEmail, testMessages, deployment.Clock.Now())
	holder := takeLocks(t, deployment, lockTestMessages)
	var got awayAnswer
	sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, admin, testMessageRequest(t, api, "kate@example.org")), "the test message did not wait")

	// When the earlier ones stop counting before its turn comes.
	deployment.Clock.Advance(15 * time.Minute)
	require.NoError(t, holder.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, sent))

	// Then
	assert.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
}

// allowanceServer is a mail account whose provider takes only so many messages
// a day, and refuses each later one for good.
type allowanceServer struct {
	allowance int

	mu         sync.Mutex
	recipients []string // of the messages it took
}

func (s *allowanceServer) script(conn *textproto.Conn) {
	smtptest.Reply(conn, "220 localhost")
	smtptest.Expect(conn, "EHLO")
	smtptest.Reply(conn, "250 localhost")
	smtptest.Expect(conn, "MAIL")
	smtptest.Reply(conn, "250 OK")
	recipient, err := conn.ReadLine()
	if err != nil {
		return
	}
	s.mu.Lock()
	taken := len(s.recipients) < s.allowance
	if taken {
		s.recipients = append(s.recipients, recipient)
	}
	s.mu.Unlock()
	if !taken {
		smtptest.Reply(conn, "550 Daily limit reached")
		return
	}
	smtptest.Reply(conn, "250 OK")
	smtptest.Expect(conn, "DATA")
	smtptest.Reply(conn, "354 Go ahead")
	if _, err := conn.ReadDotBytes(); err != nil {
		return
	}
	smtptest.Reply(conn, "250 OK")
}

// However many test messages administrators ask for over a day, they leave room
// in a small daily allowance for amplop's other mail, e.g. a password reset
// link.
func TestSystemEmailTestMessagesLeaveAllowance(t *testing.T) {
	t.Parallel()
	// Given a provider that takes 100 messages a day, as Resend's free plan
	// does (https://resend.com/docs/knowledge-base/account-quotas-and-limits),
	// and an administrator who asked for as many test messages in that day.
	const allowance = 100
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	admin := deployment.Admin(t)
	provider := &allowanceServer{allowance: allowance}
	status, body := saveSystemEmail(t, api, admin, plainSettings(smtptest.Scripted(t, provider.script)))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	for range allowance {
		answerOf(t, admin, testMessageRequest(t, api, "kate@example.org"))
		// The last comes 23 hours after the first, and no 15 minutes hold more
		// than two.
		deployment.Clock.Advance(14 * time.Minute)
	}

	// When a member asks for a password reset link.
	askResetLink(t, deployment, api, servertest.MemberEmail)
	deployment.WaitForJobs(t)

	// Then the provider took it, after as many test messages as a day's limit
	// allows.
	provider.mu.Lock()
	defer provider.mu.Unlock()
	want := slices.Repeat([]string{"RCPT TO:<kate@example.org>"}, dailyTestMessages)
	assert.Equal(t, append(want, "RCPT TO:<"+servertest.MemberEmail+">"), provider.recipients)
}

// The member may not read, save, or test the system email settings.
func TestSystemEmailMemberRefused(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	requests := map[string]*http.Request{
		"read": systemEmailRequest(t, api, http.MethodGet, "", nil),
		"save": systemEmailRequest(t, api, http.MethodPut, "", map[string]any{
			"host": "127.0.0.1", "port": 25, "security": "none", "fromAddress": "amplop@example.com", "fromName": "amplop",
			"currentPassword": servertest.MemberPassword,
		}),
		"test": testMessageRequest(t, api, "kate@example.org"),
	}

	for name, request := range requests {
		t.Run(name, func(t *testing.T) {
			status, body := sendRequest(t, member, request)

			require.Equal(t, http.StatusForbidden, status, "body: %s", body)
			var problem struct{ Type string }
			require.NoError(t, json.Unmarshal(body, &problem))
			assert.Equal(t, "/api/v0/problems/forbidden", problem.Type)
		})
	}
}

// systemEmailSettings is the saved system email settings as the API
// answers them.
type systemEmailSettings struct {
	Host             string
	Port             int
	Security         string
	Username         string
	HasPassword      bool
	FromAddress      string
	FromName         string
	TestedAt         *time.Time
	SavedAt          time.Time
	SavedByEmail     string
	ChangeShownUntil *time.Time
}

// inputError is one field error of a 422 answer.
type inputError struct{ Location, Message string }

// inputErrors returns the field errors of the 422 answer body.
func inputErrors(t *testing.T, body []byte) []inputError {
	t.Helper()
	var problem struct{ Errors []inputError }
	require.NoError(t, json.Unmarshal(body, &problem))
	return problem.Errors
}

// signInSettings returns settings that reach server and sign in with
// smtptest's account.
func signInSettings(server systememail.Server) map[string]any {
	return map[string]any{
		"host": server.Host, "port": server.Port, "security": string(server.Security),
		"username": smtptest.Username, "password": smtptest.Password,
		"fromAddress": "amplop@example.com", "fromName": "amplop",
	}
}

// plainSettings returns settings that reach server without signing in.
func plainSettings(server systememail.Server) map[string]any {
	return map[string]any{
		"host": server.Host, "port": server.Port, "security": string(server.Security),
		"fromAddress": "amplop@example.com", "fromName": "amplop",
	}
}

// systemEmailRequest returns a request to api with method, at path or at
// the system email settings when path is empty, with body as JSON unless
// it is nil.
func systemEmailRequest(t *testing.T, api *servertest.Copy, method, path string, body any) *http.Request {
	t.Helper()
	if path == "" {
		path = "/api/v0/system-email"
	}
	var payload []byte
	if body != nil {
		var err error
		payload, err = json.Marshal(body)
		require.NoError(t, err)
	}
	request, err := http.NewRequestWithContext(t.Context(), method, api.URL.JoinPath(path).String(), bytes.NewReader(payload))
	require.NoError(t, err)
	if body != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	return request
}

// testMessageRequest returns a request to api for a test message to
// recipient.
func testMessageRequest(t *testing.T, api *servertest.Copy, recipient string) *http.Request {
	t.Helper()
	return systemEmailRequest(t, api, http.MethodPost, "/api/v0/system-email/test-message", map[string]string{"recipient": recipient})
}

// saveSystemEmail saves settings through api as admin, and returns the
// answer's status and body.
func saveSystemEmail(t *testing.T, api *servertest.Copy, admin *http.Client, settings map[string]any) (int, []byte) {
	t.Helper()
	// The administrator's password, unless the test gives one.
	body := map[string]any{"currentPassword": servertest.AdminPassword}
	maps.Copy(body, settings)
	return sendRequest(t, admin, systemEmailRequest(t, api, http.MethodPut, "", body))
}

// readSystemEmail returns the settings api answers admin, nil when none
// are saved.
func readSystemEmail(t *testing.T, api *servertest.Copy, admin *http.Client) *systemEmailSettings {
	t.Helper()
	var answer struct {
		Data struct{ Settings *systemEmailSettings }
	}
	getJSON(t, admin, api.URL.JoinPath("/api/v0/system-email").String(), http.StatusOK, &answer)
	return answer.Data.Settings
}

// markTested sets the saved settings' tested time to an hour before the
// deployment clock's time, as a passed test would, and returns it.
func markTested(t *testing.T, deployment *servertest.Deployment) time.Time {
	t.Helper()
	tested := deployment.Clock.Now().Add(-time.Hour)
	_, err := deployment.DB.Exec(t.Context(), "UPDATE system_email SET tested_at = $1", tested)
	require.NoError(t, err)
	return tested
}

// auditEventCount returns how many audit events deployment's database
// holds.
func auditEventCount(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM audit_events").Scan(&count))
	return count
}

// adminID returns the ID of the template's administrator.
func adminID(t *testing.T, deployment *servertest.Deployment) int64 {
	t.Helper()
	var id int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT id FROM users WHERE email = $1", servertest.AdminEmail).Scan(&id))
	return id
}

// sendWarning returns the one warning deployment logged for a failed
// system email send.
func sendWarning(t *testing.T, deployment *servertest.Deployment) string {
	t.Helper()
	var warnings []string
	for line := range strings.Lines(deployment.Logs()) {
		if strings.Contains(line, `msg="system email send failed"`) {
			warnings = append(warnings, line)
		}
	}
	require.Len(t, warnings, 1, "logs: %s", deployment.Logs())
	return warnings[0]
}
