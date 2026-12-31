package apitests

import (
	"encoding/base64"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// validationType is the problem type of a refused input.
const validationType = "/api/v0/problems/validation-error"

// linkEmailMessage is the input error for an email the link was not sent
// to. It names no address.
const linkEmailMessage = "Enter the email address this link was sent to."

// savedMember is a member's row as registration saves it.
type savedMember struct {
	Role            string
	EmailVerifiedAt time.Time
	CreatedAt       time.Time
}

// savedMemberOf returns the saved row of the member id.
func savedMemberOf(t *testing.T, deployment *servertest.Deployment, id int64) savedMember {
	t.Helper()
	var member savedMember
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT role, email_verified_at, created_at FROM users WHERE id = $1", id).
		Scan(&member.Role, &member.EmailVerifiedAt, &member.CreatedAt))
	member.EmailVerifiedAt, member.CreatedAt = member.EmailVerifiedAt.UTC(), member.CreatedAt.UTC()
	return member
}

// A delivered link creates a member with its email, typed in any case,
// verified and joined at the clock's time, who signs in with the password.
// It signs no one in and records one member-registered event with no actor.
func TestRegistrationCompletion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// after changes the deployment once the link is delivered.
		after func(t *testing.T, api *servertest.Copy, admin *http.Client)
	}{
		{name: "a delivered link completes"},
		{
			// A pause holds back only links not yet sent.
			name: "while paused, a delivered link completes",
			after: func(t *testing.T, api *servertest.Copy, admin *http.Client) {
				t.Helper()
				pauseRegistration(t, api, admin)
				require.Equal(t, "paused", readRegistration(t, api, admin).Status)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := openRegistration(t, api, admin)
			events := registeredEvents(t, deployment)
			const email = "kate@example.org"
			secret := sendLink(t, deployment, api, mailServer, email)
			sendLink(t, deployment, api, mailServer, email)
			sendLink(t, deployment, api, mailServer, "other@example.org")
			if tt.after != nil {
				tt.after(t, api, admin)
			}
			deployment.Clock.Advance(time.Minute)
			at := deployment.Clock.Now()

			got := answerOf(t, deployment.Client, completionRequest(t, api, secret, "Kate@Example.org", memberPassword))

			require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
			ids := memberIDs(t, deployment, email)
			require.Len(t, ids, 1)
			assert.JSONEq(t, `{"data":{"id":`+strconv.FormatInt(ids[0], 10)+`,"email":"`+email+`"}}`, string(got.body))
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, savedMember{Role: "member", EmailVerifiedAt: at, CreatedAt: at}, savedMemberOf(t, deployment, ids[0]))
			assert.Equal(t, []registeredEvent{{Target: ids[0], At: at}}, registeredEvents(t, deployment)[len(events):])
			status, body := postSignIn(t, api, servertest.NewClient(t), email, memberPassword)
			assert.Equal(t, http.StatusCreated, status, "body: %s", body)
		})
	}
}

// A completion registration refuses answers why, and creates no member.
func TestRegistrationCompletionRefused(t *testing.T) {
	t.Parallel()
	// unknownSecret is well formed, and no link has it.
	unknownSecret := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("u", 32)))
	closeRegistration := func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, admin *http.Client) {
		t.Helper()
		status, body := sendRequest(t, admin, settingsSave(t, api, closeBody))
		require.Equal(t, http.StatusOK, status, "body: %s", body)
	}
	expire := func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy, _ *http.Client) {
		t.Helper()
		deployment.Clock.Advance(24 * time.Hour)
	}

	// The rows follow checkCompletion's order of refusals. Each comes
	// before the registration row's lock, which the test holds, and before
	// the password hash, for which the copy has too little memory, so a
	// guessed secret waits for no completion and costs no hash.
	for _, c := range []struct {
		name        string
		change      func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, admin *http.Client)
		secret      string // "" sends the delivered link's
		email       string
		password    string
		status      int
		problemType string
		location    string
		message     string // the input error's, for a 422
	}{
		{name: "malformed secret", secret: "not-a-secret", status: http.StatusNotFound, problemType: registrationLinkInvalidType},
		{name: "unknown secret", secret: unknownSecret, status: http.StatusNotFound, problemType: registrationLinkInvalidType},
		{name: "expired link", change: expire, status: http.StatusNotFound, problemType: registrationLinkInvalidType},
		{name: "closed", change: closeRegistration, status: http.StatusConflict, problemType: registrationClosedType},
		{name: "closed, another email", change: closeRegistration, email: "alice@example.org", status: http.StatusConflict, problemType: registrationClosedType},
		{name: "expired link, another email", change: expire, email: "alice@example.org", status: http.StatusNotFound, problemType: registrationLinkInvalidType},
		{name: "another email", email: "alice@example.org", status: http.StatusUnprocessableEntity, problemType: validationType, location: "body.email", message: linkEmailMessage},
		{name: "hidden character in the email", email: "kate\u200b@example.org", status: http.StatusUnprocessableEntity, problemType: validationType, location: "body.email", message: "Enter an email address, like name@example.com."},
		{name: "short password", password: "too short", status: http.StatusUnprocessableEntity, problemType: validationType, location: "body.password", message: "Use 15 to 128 characters."},
		{name: "a member's email with the link", email: servertest.MemberEmail, status: http.StatusUnprocessableEntity, problemType: validationType, location: "body.email", message: linkEmailMessage},
		{name: "a member's email with an unknown secret", secret: unknownSecret, email: servertest.MemberEmail, status: http.StatusNotFound, problemType: registrationLinkInvalidType},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{HashMemory: 1})
			admin := deployment.Admin(t)
			// Saving system email checks the administrator's password, which
			// api has too little memory for.
			mailServer := openRegistration(t, deployment.StartCopy(t, servertest.CopyOptions{}), admin)
			events := registeredEvents(t, deployment)
			const email = "kate@example.org"
			secret := sendLink(t, deployment, api, mailServer, email)
			if c.change != nil {
				c.change(t, deployment, api, admin)
			}
			if c.secret != "" {
				secret = c.secret
			}
			typed, password := email, memberPassword
			if c.email != "" {
				typed = c.email
			}
			if c.password != "" {
				password = c.password
			}
			takeLocks(t, deployment, lockRegistrationRow)

			status, body := sendRequest(t, deployment.Client, completionRequest(t, api, secret, typed, password))

			require.Equal(t, c.status, status, "body: %s", body)
			problemType, location := problemOf(t, body)
			assert.Equal(t, c.problemType, problemType)
			assert.Equal(t, c.location, location)
			if c.message != "" {
				assert.Equal(t, c.message, inputMessageOf(t, body))
			}
			assert.NotContains(t, string(body), email, "the answer names no address")
			assert.NotContains(t, string(body), typed, "the answer repeats no input")
			assert.Empty(t, memberIDs(t, deployment, email))
			assert.Len(t, registeredEvents(t, deployment), len(events))
		})
	}

	// Links stay until they expire, so the same link completed again, or
	// another link to the same email, finds the account the first made.
	for _, c := range []struct {
		name  string
		first int // which of the two links makes the account; the first link is used again after it
	}{
		{"same link again", 0},
		{"another link to the same email", 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := openRegistration(t, api, admin)
			events := registeredEvents(t, deployment)
			const email = "kate@example.org"
			secrets := []string{sendLink(t, deployment, api, mailServer, email), sendLink(t, deployment, api, mailServer, email)}
			status, body := sendRequest(t, deployment.Client, completionRequest(t, api, secrets[c.first], email, memberPassword))
			require.Equal(t, http.StatusCreated, status, "body: %s", body)

			status, body = sendRequest(t, deployment.Client, completionRequest(t, api, secrets[0], email, memberPassword))

			require.Equal(t, http.StatusConflict, status, "body: %s", body)
			problemType, _ := problemOf(t, body)
			assert.Equal(t, registrationAccountExistsType, problemType)
			assert.Len(t, memberIDs(t, deployment, email), 1)
			assert.Len(t, registeredEvents(t, deployment)[len(events):], 1)
		})
	}
}

// A completion waits for the registration row, then judges what it finds:
// the account another completion made, a link expired meanwhile, or a
// close.
func TestRegistrationCompletionWaits(t *testing.T) {
	t.Parallel()
	const email = "kate@example.org"

	// prepare opens registration on a new deployment and delivers a link
	// to email, and returns the deployment, its copy, the link's secret and
	// the member-registered events present.
	prepare := func(t *testing.T) (*servertest.Deployment, *servertest.Copy, string, []registeredEvent) {
		t.Helper()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := openRegistration(t, api, deployment.Admin(t))
		return deployment, api, sendLink(t, deployment, api, mailServer, email), registeredEvents(t, deployment)
	}

	t.Run("two at once", func(t *testing.T) {
		t.Parallel()
		deployment, api, secret, events := prepare(t)
		holder := takeLocks(t, deployment, lockRegistrationRow)
		requests := []*http.Request{
			completionRequest(t, api, secret, email, memberPassword),
			completionRequest(t, api, secret, email, memberPassword),
		}

		got := make([]awayAnswer, len(requests))
		var sent []<-chan error
		for i, request := range requests {
			sent = append(sent, postgrestest.Blocked(t, deployment.DB, sendInto(&got[i], deployment.Client, request), "completion %d did not wait for the registration row", i))
		}
		require.NoError(t, holder.Rollback(t.Context()))
		for _, done := range sent {
			require.NoError(t, postgrestest.Receive(t, done, "a completion did not end"))
		}

		assert.ElementsMatch(t, []int{http.StatusCreated, http.StatusConflict}, []int{got[0].status, got[1].status})
		for _, answer := range got {
			if answer.status != http.StatusConflict {
				continue
			}
			problemType, _ := problemOf(t, answer.body)
			assert.Equal(t, registrationAccountExistsType, problemType)
		}
		assert.Len(t, memberIDs(t, deployment, email), 1)
		assert.Len(t, registeredEvents(t, deployment)[len(events):], 1)
	})

	t.Run("expired meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment, api, secret, events := prepare(t)
		holder := takeLocks(t, deployment, lockRegistrationRow)
		request := completionRequest(t, api, secret, email, memberPassword)

		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, deployment.Client, request), "the completion did not wait for the registration row")
		deployment.Clock.Advance(24 * time.Hour)
		require.NoError(t, holder.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the completion did not end"))

		require.Equal(t, http.StatusNotFound, got.status, "body: %s", got.body)
		assert.Empty(t, memberIDs(t, deployment, email))
		assert.Len(t, registeredEvents(t, deployment), len(events))
	})

	// A close holds the registration row while it deletes the links.
	t.Run("closed meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment, api, secret, events := prepare(t)
		holder := takeLocks(t, deployment, "UPDATE registration SET open = false")
		_, err := holder.Exec(t.Context(), "DELETE FROM transient.registration_links")
		require.NoError(t, err)
		request := completionRequest(t, api, secret, email, memberPassword)

		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, deployment.Client, request), "the completion did not wait for the close")
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the completion did not end"))

		require.Equal(t, http.StatusConflict, got.status, "body: %s", got.body)
		problemType, _ := problemOf(t, got.body)
		assert.Equal(t, registrationClosedType, problemType)
		assert.Empty(t, memberIDs(t, deployment, email))
		assert.Len(t, registeredEvents(t, deployment), len(events))
	})
}

// A completion refused at its last write, the event, or at commit is a
// fixed 500 that creates no member and keeps the link.
func TestRegistrationCompletionRollsBack(t *testing.T) {
	t.Parallel()
	const refuse = `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`

	for _, c := range []struct{ name, trigger string }{
		{"event not recorded", "CREATE TRIGGER refuse_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
		{"commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON audit_events DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			mailServer := openRegistration(t, api, deployment.Admin(t))
			events := registeredEvents(t, deployment)
			const email = "kate@example.org"
			secret := sendLink(t, deployment, api, mailServer, email)
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			status, body := sendRequest(t, deployment.Client, servertest.ExpectStatus(completionRequest(t, api, secret, email, memberPassword), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused")
			assert.Empty(t, memberIDs(t, deployment, email))
			assert.Len(t, registeredEvents(t, deployment), len(events))
			assert.Len(t, registrationLinks(t, deployment), 1)
		})
	}
}
