package apitests

import (
	"crypto/sha256"
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// requestedBody is every accepted request's answer.
const requestedBody = `{"data":{"status":"requested"}}`

// visitorClient is the prefix a server test's client is counted by: it
// connects from the loopback address.
const visitorClient = "127.0.0.1/32"

// otherClient is a prefix no server test's client is counted by.
const otherClient = "192.0.2.1/32"

// A new email gets a link whose secret only the email holds; an email with
// an account, active or deactivated, gets a notice; an email that got its
// messages' worth gets nothing. All get the same answer, and each request
// is saved with the client's prefix and its outcome.
func TestRegistrationRequest(t *testing.T) {
	t.Parallel()

	t.Run("new email", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := openRegistration(t, api, deployment.Admin(t))
		before := len(mailServer.Messages())
		deployment.Clock.Advance(30 * time.Minute)
		at := deployment.Clock.Now()

		status, body := sendRequest(t, deployment.Client, linkRequest(t, api, "Visitor@Example.org"))

		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.JSONEq(t, requestedBody, string(body))
		messages := mailServer.Messages()[before:]
		require.Len(t, messages, 1)
		assert.Equal(t, "visitor@example.org", messages[0].To)
		assert.Equal(t, "Create your amplop account", messageSubject(t, messages[0]))
		secret := linkSecret(t, messages[0], registerCompletePath)
		assert.Equal(t, "Someone asked to create an account on amplop at "+servertest.PublicURL+" with this email address.\r\n\r\n"+
			"To create it, open this link and choose a password:\r\n\r\n"+
			servertest.PublicURL+"/register/complete#secret="+secret+"\r\n\r\n"+
			"The link expires in 24 hours. If you didn't ask for this, you can ignore this email. No account is created unless the link is used.\r\n", messageText(t, messages[0]))
		raw, err := base64.RawURLEncoding.Strict().DecodeString(secret)
		require.NoError(t, err)
		hash := sha256.Sum256(raw)
		assert.Equal(t, []registrationLink{{hash[:], "visitor@example.org", at, at.Add(24 * time.Hour)}}, registrationLinks(t, deployment))
		assert.Equal(t, []registrationAttempt{{"visitor@example.org", visitorClient, "link", at}}, registrationAttempts(t, deployment))
		assert.NotContains(t, deployment.Logs(), secret)
	})

	// The answer must not depend on the account's state, so a deactivated
	// account gets the notice too.
	for _, c := range []struct {
		name        string
		deactivated bool
	}{
		{"email with an account", false},
		{"email of a deactivated account", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := openRegistration(t, api, deployment.Admin(t))
			before := len(mailServer.Messages())
			if c.deactivated {
				_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE email = $2", deployment.Clock.Now(), servertest.MemberEmail)
				require.NoError(t, err)
			}
			at := deployment.Clock.Now()

			status, body := sendRequest(t, deployment.Client, linkRequest(t, api, servertest.MemberEmail))

			require.Equal(t, http.StatusOK, status, "body: %s", body)
			assert.JSONEq(t, requestedBody, string(body))
			messages := mailServer.Messages()[before:]
			require.Len(t, messages, 1)
			assert.Equal(t, servertest.MemberEmail, messages[0].To)
			assert.Equal(t, "Your email address already has an amplop account", messageSubject(t, messages[0]))
			assert.Equal(t, "Someone asked to create an account on amplop at "+servertest.PublicURL+" with this email address. You already have an account there, so no new one was created.\r\n\r\n"+
				"To use your account, sign in here:\r\n\r\n"+
				servertest.PublicURL+"/sign-in\r\n\r\n"+
				"If you didn't ask for this, you can ignore this email. Your account has not changed.\r\n", messageText(t, messages[0]))
			assert.Empty(t, registrationLinks(t, deployment))
			assert.Equal(t, []registrationAttempt{{servertest.MemberEmail, visitorClient, "notice", at}}, registrationAttempts(t, deployment))
		})
	}

	// An email's limit counts the links and notices it got: past it the
	// email gets nothing, and the same answer. Skipped requests count toward
	// no email's limit, or asking could keep an email locked out, and other
	// emails' messages count toward none either. One under each limit
	// still sends.
	for _, c := range []struct {
		name    string
		email   string // whose attempts are saved
		client  string
		outcome string
		n       int
		age     time.Duration
		sends   bool
	}{
		{"3 links in the hour", "visitor@example.org", otherClient, "link", 3, 59 * time.Minute, false},
		{"3 notices in the hour", "visitor@example.org", otherClient, "notice", 3, 59 * time.Minute, false},
		{"5 in the day", "visitor@example.org", otherClient, "link", 5, 23 * time.Hour, false},
		{"3 an hour ago", "visitor@example.org", otherClient, "link", 3, time.Hour, true},
		{"4 skipped", "visitor@example.org", otherClient, "skipped", 4, time.Minute, true},
		{"3 links to another email", "other@example.org", otherClient, "link", 3, time.Minute, true},
		{"2 in the hour", "visitor@example.org", otherClient, "link", 2, 59 * time.Minute, true},
		{"4 in the day", "visitor@example.org", otherClient, "link", 4, 23 * time.Hour, true},
		{"9 from this client", "other@example.org", visitorClient, "skipped", 9, 14 * time.Minute, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := openRegistration(t, api, deployment.Admin(t))
			before := len(mailServer.Messages())
			saveAttempts(t, deployment, c.n, c.email, c.client, c.outcome, deployment.Clock.Now().Add(-c.age))

			status, body := sendRequest(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))

			require.Equal(t, http.StatusOK, status, "body: %s", body)
			assert.JSONEq(t, requestedBody, string(body))
			attempts := registrationAttempts(t, deployment)
			require.Len(t, attempts, c.n+1)
			if c.sends {
				assert.Len(t, mailServer.Messages()[before:], 1)
				assert.Equal(t, "link", attempts[c.n].Outcome)
				assert.Len(t, registrationLinks(t, deployment), 1)
				return
			}
			assert.Empty(t, mailServer.Messages()[before:])
			assert.Equal(t, "skipped", attempts[c.n].Outcome)
			assert.Empty(t, registrationLinks(t, deployment))
		})
	}
}

// A request registration cannot answer as asked is refused with its
// reason.
func TestRegistrationRequestRefused(t *testing.T) {
	t.Parallel()

	// Closed or paused registration refuses before anything is counted or
	// sent, even a client over its limit, and before the lock every request
	// shares, which the test holds: queued requests would hold connections
	// other routes need.
	for _, c := range []struct {
		name   string
		paused bool
	}{
		{"closed", false},
		{"paused", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			if c.paused {
				admin := deployment.Admin(t)
				openRegistration(t, api, admin)
				pauseRegistration(t, api, admin)
			}
			saveAttempts(t, deployment, 10, "other@example.org", visitorClient, "link", deployment.Clock.Now().Add(-time.Minute))
			takeLocks(t, deployment, lockRegistrationAttempts)

			status, body := sendRequest(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))

			require.Equal(t, http.StatusConflict, status, "body: %s", body)
			problemType, _ := problemOf(t, body)
			assert.Equal(t, registrationClosedType, problemType)
			assert.Len(t, registrationAttempts(t, deployment), 10)
			assert.Empty(t, registrationLinks(t, deployment))
		})
	}

	t.Run("invalid email", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		openRegistration(t, api, deployment.Admin(t))

		status, body := sendRequest(t, deployment.Client, linkRequest(t, api, "Visitor <visitor@example.org>"))

		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
		_, location := problemOf(t, body)
		assert.Equal(t, "body.email", location)
		assert.Empty(t, registrationAttempts(t, deployment))
	})

	// Too many requests from this client or from everyone are refused with
	// the wait, counted before the email's own limit, so a 429 never depends
	// on the email. Only the limit on everyone warns the administrator.
	const everyoneWarning = `msg="registration limit on everyone reached"`
	for _, c := range []struct {
		name       string
		save       func(t *testing.T, deployment *servertest.Deployment, at time.Time)
		retryAfter string
		warning    string // the log's warning, "" for none
	}{
		{
			name: "10 from this client in 15 minutes",
			save: func(t *testing.T, deployment *servertest.Deployment, at time.Time) {
				t.Helper()
				saveAttempts(t, deployment, 10, "other@example.org", visitorClient, "skipped", at.Add(-5*time.Minute))
			},
			retryAfter: "600",
		},
		{
			name: "50 from everyone in the hour",
			save: func(t *testing.T, deployment *servertest.Deployment, at time.Time) {
				t.Helper()
				saveAttempts(t, deployment, 50, "other@example.org", otherClient, "skipped", at.Add(-20*time.Minute))
			},
			retryAfter: "2400",
			warning:    everyoneWarning + " wait=40m0s",
		},
		{
			name: "this client and the email both full",
			save: func(t *testing.T, deployment *servertest.Deployment, at time.Time) {
				t.Helper()
				saveAttempts(t, deployment, 3, "visitor@example.org", otherClient, "link", at.Add(-time.Minute))
				saveAttempts(t, deployment, 10, "other@example.org", visitorClient, "link", at.Add(-time.Minute))
			},
			retryAfter: "840",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := openRegistration(t, api, deployment.Admin(t))
			before := len(mailServer.Messages())
			c.save(t, deployment, deployment.Clock.Now())
			attempts := registrationAttempts(t, deployment)

			got := answerOf(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))

			require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
			problemType, _ := problemOf(t, got.body)
			assert.Equal(t, registrationThrottledType, problemType)
			assert.Equal(t, c.retryAfter, got.header.Get("Retry-After"))
			assert.Equal(t, attempts, registrationAttempts(t, deployment))
			assert.Empty(t, mailServer.Messages()[before:])
			assert.NotContains(t, deployment.Logs(), "visitor@example.org", "the log names no email")
			if c.warning == "" {
				assert.NotContains(t, deployment.Logs(), everyoneWarning)
				return
			}
			assert.Contains(t, deployment.Logs(), c.warning)
		})
	}

	// A failed send is a 502. Its attempt counts, and its link stays: a send
	// that timed out may still arrive. The mail server's reply, which can
	// quote the message, is logged only for the notice: the link's message
	// holds a secret.
	for _, c := range []struct {
		name, email, outcome, purpose string
		links                         int
		private                       bool
	}{
		{"link not sent", "visitor@example.org", "link", "registration link", 1, true},
		{"notice not sent", servertest.MemberEmail, "notice", "registration notice", 0, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			refusing := &smtptest.Server{Security: systememail.SecurityNone, RejectRcpt: true}
			status, body := saveSystemEmail(t, api, admin, plainSettings(refusing.Start(t)))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			markTested(t, deployment)
			status, body = sendRequest(t, admin, settingsSave(t, api, openBody))
			require.Equal(t, http.StatusOK, status, "body: %s", body)

			status, body = sendRequest(t, deployment.Client, linkRequest(t, api, c.email))

			require.Equal(t, http.StatusBadGateway, status, "body: %s", body)
			problemType, _ := problemOf(t, body)
			assert.Equal(t, emailNotSentType, problemType)
			assert.NotContains(t, string(body), "550", "the mail server's reply stays out of the answer")
			attempts := registrationAttempts(t, deployment)
			require.Len(t, attempts, 1)
			assert.Equal(t, c.outcome, attempts[0].Outcome)
			assert.Len(t, registrationLinks(t, deployment), c.links)
			warning := sendWarning(t, deployment)
			assert.Contains(t, warning, `purpose="`+c.purpose+`"`)
			if c.private {
				assert.NotContains(t, deployment.Logs(), "No such user", "the server's reply stays out of the log")
				return
			}
			assert.Contains(t, warning, "No such user")
		})
	}

	// Attempts older than a day are deleted by an accepted request only: a
	// refused one saves and deletes nothing. Expired links are left to the
	// cleanup.
	t.Run("old attempts kept", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		openRegistration(t, api, deployment.Admin(t))
		at := deployment.Clock.Now()
		saveAttempts(t, deployment, 1, "old@example.org", otherClient, "link", at.Add(-25*time.Hour))
		saveAttempts(t, deployment, 10, "other@example.org", visitorClient, "link", at.Add(-time.Minute))

		got := answerOf(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))

		require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
		assert.Len(t, registrationAttempts(t, deployment), 11)
	})

	t.Run("old attempts deleted", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		openRegistration(t, api, deployment.Admin(t))
		at := deployment.Clock.Now()
		saveAttempts(t, deployment, 1, "old@example.org", otherClient, "link", at.Add(-24*time.Hour))
		_, err := deployment.DB.Exec(t.Context(), `INSERT INTO registration_links (token_hash, email, created_at, expires_at)
			VALUES (decode('01', 'hex'), 'old@example.org', $1::timestamptz - interval '2 days', $1::timestamptz - interval '1 day')`, at)
		require.NoError(t, err)

		status, body := sendRequest(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))

		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.Equal(t, []registrationAttempt{{"visitor@example.org", visitorClient, "link", at}}, registrationAttempts(t, deployment))
		assert.Len(t, registrationLinks(t, deployment), 2)
	})

	// A saved system email password that no longer decrypts fails the
	// request as a server error after its link is saved, sends nothing,
	// and pauses registration, so the next request is refused. When the
	// pause itself is refused, the logged cause names it.
	for _, c := range []struct {
		name        string
		refuseClear bool
	}{
		{"unreadable password", false},
		{"unreadable password, pause refused", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := &smtptest.Server{Security: systememail.SecuritySTARTTLS}
			status, body := saveSystemEmail(t, api, admin, signInSettings(mailServer.Start(t)))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			_, err := deployment.DB.Exec(t.Context(), "UPDATE system_email SET password_key_id = '9'")
			require.NoError(t, err)
			markTested(t, deployment)
			resp := put(t, admin, api.URL.JoinPath(registrationSettingsPath).String(), `{"open":true}`)
			require.Equal(t, http.StatusOK, resp.StatusCode)
			if c.refuseClear {
				_, err = deployment.DB.Exec(t.Context(), `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
				$$ BEGIN RAISE EXCEPTION 'tested time write refused'; END $$;
				CREATE TRIGGER refuse_write BEFORE UPDATE ON system_email FOR EACH ROW EXECUTE FUNCTION refuse_write()`)
				require.NoError(t, err)
			}

			status, body = sendRequest(t, deployment.Client, servertest.ExpectStatus(linkRequest(t, api, "visitor@example.org"), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.Empty(t, mailServer.Messages())
			assert.Equal(t, 1, registrationLinkCount(t, deployment))
			settings := readRegistration(t, api, admin)
			if c.refuseClear {
				assert.Contains(t, deployment.Logs(), "tested time write refused")
				assert.Equal(t, "open", settings.Status)
				return
			}
			assert.Equal(t, "paused", settings.Status)
			assert.False(t, settings.SystemEmailTested)

			status, body = sendRequest(t, deployment.Client, linkRequest(t, api, "visitor@example.org"))

			require.Equal(t, http.StatusConflict, status, "body: %s", body)
			problemType, _ := problemOf(t, body)
			assert.Equal(t, registrationClosedType, problemType)
			assert.Equal(t, 1, registrationLinkCount(t, deployment))
		})
	}
}

// A request waits for the requests ahead of it, then judges what it finds:
// a close made meanwhile refuses it, the limit on everyone counts the
// request ahead, and the request counts from when it got the lock.
func TestRegistrationRequestWaits(t *testing.T) {
	t.Parallel()

	t.Run("counted from the lock", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		openRegistration(t, api, deployment.Admin(t))
		holder := takeLocks(t, deployment, lockRegistrationAttempts)

		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, deployment.Client, linkRequest(t, api, "visitor@example.org")), "the request did not wait")
		deployment.Clock.Advance(time.Hour)
		at := deployment.Clock.Now()
		require.NoError(t, holder.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.Equal(t, []registrationAttempt{{"visitor@example.org", visitorClient, "link", at}}, registrationAttempts(t, deployment))
	})

	t.Run("closed meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := openRegistration(t, api, deployment.Admin(t))
		before := len(mailServer.Messages())
		holder := takeLocks(t, deployment, lockRegistrationAttempts)
		request := linkRequest(t, api, "visitor@example.org")

		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, deployment.Client, request), "the request did not wait for the requests ahead")
		_, err := holder.Exec(t.Context(), "UPDATE registration SET open = false")
		require.NoError(t, err)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

		require.Equal(t, http.StatusConflict, got.status, "body: %s", got.body)
		problemType, _ := problemOf(t, got.body)
		assert.Equal(t, registrationClosedType, problemType)
		assert.Empty(t, registrationAttempts(t, deployment))
		assert.Empty(t, registrationLinks(t, deployment))
		assert.Empty(t, mailServer.Messages()[before:])
	})

	// With room for one more under the limit on everyone, of two requests
	// at once one is accepted and one refused.
	t.Run("room for one", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := openRegistration(t, api, deployment.Admin(t))
		before := len(mailServer.Messages())
		saveAttempts(t, deployment, 49, "other@example.org", otherClient, "skipped", deployment.Clock.Now().Add(-10*time.Minute))
		holder := takeLocks(t, deployment, lockRegistrationAttempts)
		requests := []*http.Request{linkRequest(t, api, "visitor@example.org"), linkRequest(t, api, "kate@example.org")}

		got := make([]awayAnswer, len(requests))
		var sent []<-chan error
		for i, request := range requests {
			sent = append(sent, postgrestest.Blocked(t, deployment.DB, sendInto(&got[i], deployment.Client, request), "request %d did not wait for the requests ahead", i))
		}
		require.NoError(t, holder.Rollback(t.Context()))
		for _, done := range sent {
			require.NoError(t, postgrestest.Receive(t, done, "a request did not end"))
		}

		assert.ElementsMatch(t, []int{http.StatusOK, http.StatusTooManyRequests}, []int{got[0].status, got[1].status})
		assert.Len(t, registrationAttempts(t, deployment), 50)
		assert.Len(t, mailServer.Messages()[before:], 1)
	})
}

// A request refused at its last write, the link's insert, or at commit is a
// fixed 500 that saves and sends nothing: the email is sent only once the
// link is saved for good.
func TestRegistrationRequestRollsBack(t *testing.T) {
	t.Parallel()
	const refuse = `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`

	for _, c := range []struct{ name, trigger string }{
		{"link not saved", "CREATE TRIGGER refuse_write BEFORE INSERT ON registration_links FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
		{"commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON registration_links DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := openRegistration(t, api, deployment.Admin(t))
			before := len(mailServer.Messages())
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			status, body := sendRequest(t, deployment.Client, servertest.ExpectStatus(linkRequest(t, api, "visitor@example.org"), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused")
			assert.Empty(t, registrationAttempts(t, deployment))
			assert.Empty(t, registrationLinks(t, deployment))
			assert.Empty(t, mailServer.Messages()[before:])
		})
	}
}
