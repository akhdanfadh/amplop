package apitests

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// The answers a sign-in step refuses with.
const (
	invalidCredentialsType = "/api/v0/problems/invalid-credentials"
	accountDeactivatedType = "/api/v0/problems/account-deactivated"
	signInThrottledType    = "/api/v0/problems/sign-in-throttled"
	challengeInvalidType   = "/api/v0/problems/sign-in-challenge-invalid"
	invalidSignInCodeType  = "/api/v0/problems/invalid-sign-in-code"
	codeThrottledType      = "/api/v0/problems/totp-throttled"
)

// pairFailures is how many failed sign-ins one email may have from one
// client: session's pairLimit.
const pairFailures = 5

// sessionLifetime is how long a session lives at most: session's
// maxLifetime.
const sessionLifetime = 30 * 24 * time.Hour

// otherClient is a prefix no server test's client is counted by.
const otherClient = "192.0.2.1/32"

// The bodies of a sign-in that is done, and of one that asks for a code.
const (
	signInCompleteBody = `{"data":{"step":"complete"}}`
	signInCodeBody     = `{"data":{"step":"totp"}}`
)

// A sign-in without two-factor authentication is complete: it gives the
// browser a session cookie that lives as long as the saved session, keeps
// where the session was started from, and deletes the member's expired
// sessions and challenges. Only its own attempt is given back.
func TestSessionSignIn(t *testing.T) {
	t.Parallel()
	// Given a member with a live session, two expired ones, an expired
	// challenge and a failed sign-in, and an administrator with expired
	// sessions.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)
	// The clock moves away from the template's sign-ins, so the new session
	// is the only one signed in at its time.
	deployment.Clock.Advance(time.Hour)
	now := deployment.Clock.Now()
	member, admin := memberID(t, deployment, servertest.MemberEmail), adminID(t, deployment)
	saveExpiredSessions(t, deployment, member)
	saveExpiredSessions(t, deployment, admin)
	live := rowsOf(t, deployment, "transient.sessions", member) - expiredSessions
	_, err := deployment.DB.Exec(t.Context(), "INSERT INTO transient.sign_in_challenges (token_hash, user_id, expires_at) VALUES (sha256('expired'), $1, $2)", member, now)
	require.NoError(t, err)
	status, body := postSignIn(t, api, client, servertest.MemberEmail, "a wrong password")
	require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
	request := signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)
	request.Header.Set("User-Agent", "the member's browser")

	// When the member signs in.
	got := answerOf(t, client, request)

	// Then the browser has a session and no unfinished sign-in.
	require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
	assert.JSONEq(t, signInCompleteBody, string(got.body))
	saved := newestSession(t, deployment, member)
	assert.Equal(t, now, saved.CreatedAt)
	secret := assertSetsCookie(t, got.header, sessionCookieName, saved.ExpiresAt.Sub(now))
	assert.NotContains(t, string(got.body), secret)
	assertClearsCookie(t, got.header, challengeCookieName)

	// And the session keeps this request's browser and address.
	assert.Equal(t, "the member's browser", saved.UserAgent)
	assert.Equal(t, "127.0.0.1", saved.SignedInFrom)

	// And the member's expired sessions and challenge are gone, and no one
	// else's session.
	assert.Equal(t, live+1, rowsOf(t, deployment, "transient.sessions", member))
	assert.Zero(t, rowsOf(t, deployment, "transient.sign_in_challenges", member))
	assert.Equal(t, 1+expiredSessions, rowsOf(t, deployment, "transient.sessions", admin))

	// And the failed sign-in still counts, and this one does not.
	assert.Equal(t, 1, countAttempts(t, deployment, signInAttempts))
}

// An administrator without a confirmed authenticator is signed in as an
// administrator, on a session that lives as long as a member's.
func TestSessionSignInAdminWithoutTOTP(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		given func(t *testing.T, api *servertest.Copy, admin *http.Client)
	}{
		{"no authenticator", func(*testing.T, *servertest.Copy, *http.Client) {}},
		{"an unfinished one", func(t *testing.T, api *servertest.Copy, admin *http.Client) {
			startEnrollment(t, api, admin, firstAdminPassword)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an administrator with c.name.
			deployment, api, admin := adminWithoutTOTP(t)
			c.given(t, api, admin)
			client := servertest.NewClient(t)
			deployment.Clock.Advance(time.Minute)

			// When they sign in.
			got := answerOf(t, client, signInRequest(t, api, firstAdminEmail, firstAdminPassword))

			// Then the session lives as long as any, and administers.
			require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
			assert.JSONEq(t, signInCompleteBody, string(got.body))
			assertSetsCookie(t, got.header, sessionCookieName, sessionLifetime)
			saved := newestSession(t, deployment, memberID(t, deployment, firstAdminEmail))
			assert.Equal(t, sessionLifetime, saved.ExpiresAt.Sub(saved.CreatedAt))
			var current struct{ Data struct{ TOTPRequired bool } }
			getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
			assert.True(t, current.Data.TOTPRequired)
			status, body := sendJSON(t, client, http.MethodGet, api.URL.JoinPath("/api/v0/members").String(), "")
			assert.Equal(t, http.StatusOK, status, "body: %s", body)
		})
	}
}

// The right password of an account with two-factor authentication gives no
// session: it gives a challenge, a short-lived cookie that a code then
// completes, and deletes the account's expired challenges.
func TestSessionSignInAsksCode(t *testing.T) {
	t.Parallel()
	for name, email := range map[string]string{"member": servertest.MemberEmail, "administrator": servertest.AdminEmail} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given an account with two-factor authentication, and an expired
			// challenge of every account.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			saveFactor(t, deployment, memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now())
			account := memberID(t, deployment, email)
			client := servertest.NewClient(t)
			_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.sign_in_challenges (token_hash, user_id, expires_at)
				SELECT decode(md5(email), 'hex'), id, $1 FROM users`, deployment.Clock.Now())
			require.NoError(t, err)
			sessions := countRows(t, deployment, "transient.sessions")

			// When the account's password is sent.
			got := answerOf(t, client, signInRequest(t, api, email, passwordOf(email)))

			// Then the browser has a challenge and no session.
			require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
			assert.JSONEq(t, signInCodeBody, string(got.body))
			var expiresAt time.Time
			var expired int
			require.NoError(t, deployment.DB.QueryRow(t.Context(),
				"SELECT max(expires_at), count(*) FILTER (WHERE expires_at <= $2) FROM transient.sign_in_challenges WHERE user_id = $1",
				account, deployment.Clock.Now()).Scan(&expiresAt, &expired))
			secret := assertSetsCookie(t, got.header, challengeCookieName, expiresAt.Sub(deployment.Clock.Now()))
			assert.NotContains(t, string(got.body), secret)
			assert.Len(t, got.header.Values("Set-Cookie"), 1, "a session the browser has stays until the code is right")
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))

			// And the challenge is no session.
			asSession := jsonRequest(t, http.MethodGet, api.URL.JoinPath("/api/v0/sessions/current").String(), "")
			asSession.AddCookie(&http.Cookie{Name: sessionCookieName, Value: secret})
			status, body := sendRequest(t, servertest.NewClient(t), asSession)
			assert.Equal(t, http.StatusUnauthorized, status, "body: %s", body)

			// And the account's expired challenge is gone, and no one else's.
			assert.Zero(t, expired)
			assert.Equal(t, 2, countRows(t, deployment, "transient.sign_in_challenges"), "the new one and the other account's")
		})
	}

	t.Run("not for an unfinished authenticator", func(t *testing.T) {
		t.Parallel()
		// Given a member who started to set up an authenticator.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		startEnrollment(t, api, deployment.Member(t), servertest.MemberPassword)

		// When they sign in.
		status, body := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, servertest.MemberPassword)

		// Then the password is enough.
		require.Equal(t, http.StatusCreated, status, "body: %s", body)
		assert.JSONEq(t, signInCompleteBody, string(body))
	})
}

// An authenticator code or an unused backup code completes the sign-in: the
// browser gets a session, which keeps the code request's browser, and the
// member's expired sessions are deleted. Either code works once, and a
// backup code leaves the authenticator's own codes as they are.
func TestSessionSignInWithCode(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name        string
		code        func(authenticator string, backupCodes []string) string
		backupsLeft func(shown int) int
	}{
		{"authenticator code", func(authenticator string, _ []string) string { return authenticator }, func(shown int) int { return shown }},
		{"backup code", func(_ string, backupCodes []string) string {
			// Neither the first nor the last, so using up another one shows.
			return backupCodes[4]
		}, func(shown int) int { return shown - 1 }},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member with two-factor authentication and expired
			// sessions, who proved the password and mistyped one code.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			member := memberID(t, deployment, servertest.MemberEmail)
			secret, backupCodes := enrollTOTP(t, deployment, api, deployment.Member(t), servertest.MemberPassword)
			deployment.Clock.Advance(time.Hour)
			now := deployment.Clock.Now()
			saveExpiredSessions(t, deployment, member)
			live := rowsOf(t, deployment, "transient.sessions", member) - expiredSessions
			client := servertest.NewClient(t)
			startCodeSignIn(t, api, client, servertest.MemberEmail)
			status, body := sendRequest(t, client, codeRequest(t, api, "not a code"))
			require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
			authenticator := deployment.AuthenticatorCode(t, secret)
			code := c.code(authenticator, backupCodes)
			request := codeRequest(t, api, code)
			request.Header.Set("User-Agent", "the browser of the code")

			// When they send the code.
			got := answerOf(t, client, request)

			// Then the browser has a session and no unfinished sign-in.
			require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
			assert.JSONEq(t, signInCompleteBody, string(got.body))
			saved := newestSession(t, deployment, member)
			assert.Equal(t, now, saved.CreatedAt)
			cookie := assertSetsCookie(t, got.header, sessionCookieName, saved.ExpiresAt.Sub(now))
			assert.Equal(t, sessionLifetime, saved.ExpiresAt.Sub(now))
			assert.NotContains(t, string(got.body), cookie)
			assertClearsCookie(t, got.header, challengeCookieName)
			assert.Zero(t, countRows(t, deployment, "transient.sign_in_challenges"))
			assert.Equal(t, "the browser of the code", saved.UserAgent)
			assert.Equal(t, "127.0.0.1", saved.SignedInFrom)
			assert.Equal(t, live+1, rowsOf(t, deployment, "transient.sessions", member), "the expired sessions are gone")

			// And the mistyped code still counts, and this one does not.
			assert.Equal(t, 1, countAttempts(t, deployment, codeAttempts))

			// And the code is used up, and no other.
			assert.Equal(t, c.backupsLeft(len(backupCodes)), rowsOf(t, deployment, "totp_backup_codes", member))
			again := servertest.NewClient(t)
			startCodeSignIn(t, api, again, servertest.MemberEmail)
			status, body = sendRequest(t, again, codeRequest(t, api, code))
			assert.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
			if code != authenticator {
				status, body = sendRequest(t, again, codeRequest(t, api, authenticator))
				assert.Equal(t, http.StatusCreated, status, "the authenticator's code still signs in; body: %s", body)
			}
		})
	}
}

// A member keeps at most [session.MaxSessions]: a sign-in beyond that ends
// the session used longest ago, not the one signed in to first, and says
// so in one log line. Expired sessions take no place.
func TestSessionSignInAtCap(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// live is how many live sessions the member has before the sign-in.
		live     int
		withCode bool
		ended    int
	}{
		{"a password with room for one ends none", session.MaxSessions - 1, false, 0},
		{"a password at the cap ends one", session.MaxSessions, false, 1},
		{"a code at the cap ends one", session.MaxSessions, true, 1},
		{"a password above the cap ends all beyond it", session.MaxSessions + 5, false, 6},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member with c.live live sessions and two expired ones:
			// the first they signed in to is in use, and one signed in to later
			// was used longest ago. An administrator's session is newer than most.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			member := memberID(t, deployment, servertest.MemberEmail)
			first := deployment.Member(t)
			var secret string
			if c.withCode {
				secret, _ = enrollTOTP(t, deployment, api, first, servertest.MemberPassword)
			}
			signIn := func() *http.Client {
				if !c.withCode {
					client, _ := signInAs(t, api, servertest.MemberEmail, "")
					return client
				}
				client := servertest.NewClient(t)
				startCodeSignIn(t, api, client, servertest.MemberEmail)
				status, body := sendRequest(t, client, codeRequest(t, api, deployment.AuthenticatorCode(t, secret)))
				require.Equal(t, http.StatusCreated, status, "body: %s", body)
				return client
			}
			deployment.Clock.Advance(time.Hour)
			unused := signIn()
			deployment.Clock.Advance(time.Hour)
			saveSessions(t, deployment, member, c.live-2)
			deployment.Clock.Advance(time.Hour)
			admin := adminID(t, deployment)
			saveSessions(t, deployment, admin, 1)
			adminSessions := rowsOf(t, deployment, "transient.sessions", admin)
			status, body := sendRequest(t, first, currentRequest(t, api, http.MethodGet))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			saveExpiredSessions(t, deployment, member)

			// When they sign in from another browser.
			added := signIn()

			// Then they hold at most the cap, the session used longest ago ended
			// first, and no one else's did.
			assert.Equal(t, c.live+1-c.ended, rowsOf(t, deployment, "transient.sessions", member))
			assert.Equal(t, adminSessions, rowsOf(t, deployment, "transient.sessions", admin))
			for _, client := range []*http.Client{first, added} {
				status, body := sendRequest(t, client, currentRequest(t, api, http.MethodGet))
				assert.Equal(t, http.StatusOK, status, "body: %s", body)
			}
			line := `level=INFO msg="session cap reached" user_id=` + strconv.FormatInt(member, 10) + ` ended=` + strconv.Itoa(c.ended) + ` `
			if c.ended == 0 {
				status, body := sendRequest(t, unused, currentRequest(t, api, http.MethodGet))
				assert.Equal(t, http.StatusOK, status, "body: %s", body)
				assert.NotContains(t, deployment.Logs(), "session cap reached")
				return
			}
			assertSessionRefused(t, answerOf(t, unused, currentRequest(t, api, http.MethodGet)))
			assert.Len(t, logLines(deployment.Logs(), line), 1)
		})
	}
}

// A sign-in ends the session whose cookie its request carried, whoever owns
// it (OWASP ASVS 5.0.0, 7.2.4), with the step that signs in, and no other.
func TestSessionSignInReplacesSession(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name            string
		before, signsIn string
	}{
		{"another member's, at the password step", servertest.AdminEmail, servertest.MemberEmail},
		{"one's own, at the password step", servertest.MemberEmail, servertest.MemberEmail},
		{"another member's, at the code step", servertest.MemberEmail, servertest.AdminEmail},
		{"one's own, at the code step", servertest.AdminEmail, servertest.AdminEmail},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a browser signed in as c.before, with another tab open, and
			// a session of each account in another browser.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			browser, tab := templateClient(t, deployment, c.before), templateClient(t, deployment, c.before)
			before, signsIn := memberID(t, deployment, c.before), memberID(t, deployment, c.signsIn)
			saveSessions(t, deployment, before, 1)
			if signsIn != before {
				saveSessions(t, deployment, signsIn, 1)
			}
			replaced := rowsOf(t, deployment, "transient.sessions", before)
			all := countRows(t, deployment, "transient.sessions")

			// When c.signsIn signs in there.
			if c.signsIn == servertest.AdminEmail {
				startCodeSignIn(t, api, browser, c.signsIn)
				status, body := sendRequest(t, browser, codeRequest(t, api, deployment.AdminCode(t)))
				require.Equal(t, http.StatusCreated, status, "body: %s", body)
			} else {
				status, body := postSignIn(t, api, browser, c.signsIn, passwordOf(c.signsIn))
				require.Equal(t, http.StatusCreated, status, "body: %s", body)
			}

			// Then the browser is theirs, and the session it held before has
			// ended.
			assert.Equal(t, c.signsIn, emailOf(t, api, browser))
			assertSessionRefused(t, answerOf(t, tab, currentRequest(t, api, http.MethodGet)))

			// And every other session of both stays.
			assert.Equal(t, all, countRows(t, deployment, "transient.sessions"), "one ended, one new")
			if signsIn != before {
				assert.Equal(t, replaced-1, rowsOf(t, deployment, "transient.sessions", before))
			}
		})
	}
}

// Until a sign-in is complete, the browser stays signed in as it was.
func TestSessionSignInKeepsSession(t *testing.T) {
	t.Parallel()
	password := func(t *testing.T, api *servertest.Copy, _ *servertest.Deployment, browser *http.Client) awayAnswer {
		return answerOf(t, browser, signInRequest(t, api, servertest.AdminEmail, servertest.AdminPassword))
	}
	for _, c := range []struct {
		name string
		// send takes the administrator's sign-in in browser as far as it goes,
		// and returns the last answer.
		send   func(t *testing.T, api *servertest.Copy, deployment *servertest.Deployment, browser *http.Client) awayAnswer
		status int
		// cookies is how many cookies that answer sets or clears, none of them
		// the session's.
		cookies int
	}{
		{"a wrong password", func(t *testing.T, api *servertest.Copy, _ *servertest.Deployment, browser *http.Client) awayAnswer {
			return answerOf(t, browser, signInRequest(t, api, servertest.AdminEmail, "a wrong password"))
		}, http.StatusUnauthorized, 0},
		{"a deactivated account", func(t *testing.T, api *servertest.Copy, deployment *servertest.Deployment, browser *http.Client) awayAnswer {
			_, err := deployment.DB.Exec(t.Context(), deactivateMember, adminID(t, deployment))
			require.NoError(t, err)
			return password(t, api, deployment, browser)
		}, http.StatusForbidden, 0},
		{"a code is asked for", password, http.StatusCreated, 1},
		{"a wrong code", func(t *testing.T, api *servertest.Copy, _ *servertest.Deployment, browser *http.Client) awayAnswer {
			startCodeSignIn(t, api, browser, servertest.AdminEmail)
			return answerOf(t, browser, codeRequest(t, api, "a wrong code"))
		}, http.StatusUnprocessableEntity, 0},
		{"a sign-in the server ended", func(t *testing.T, api *servertest.Copy, deployment *servertest.Deployment, browser *http.Client) awayAnswer {
			startCodeSignIn(t, api, browser, servertest.AdminEmail)
			_, err := deployment.DB.Exec(t.Context(), "DELETE FROM transient.sign_in_challenges")
			require.NoError(t, err)
			return answerOf(t, browser, codeRequest(t, api, deployment.AdminCode(t)))
		}, http.StatusUnauthorized, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a browser signed in as the member.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			browser := deployment.Member(t)
			sessions := countRows(t, deployment, "transient.sessions")

			// When the administrator's sign-in there stops before its end.
			got := c.send(t, api, deployment, browser)

			// Then no session ended, and the browser is still the member's.
			require.Equal(t, c.status, got.status, "body: %s", got.body)
			assert.Len(t, got.header.Values("Set-Cookie"), c.cookies)
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
			assert.Equal(t, servertest.MemberEmail, emailOf(t, api, browser))
		})
	}
}

// A session cookie of no session signs in as none does.
func TestSessionSignInOverNoSession(t *testing.T) {
	t.Parallel()
	for name, secret := range map[string]string{
		"a cookie that is no secret":         "nonsense",
		"a cookie of a session that is gone": "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA",
		"an empty cookie":                    "",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a request with that cookie.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			sessions := countRows(t, deployment, "transient.sessions")
			request := signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)
			request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: secret})

			// When it signs in.
			got := answerOf(t, servertest.NewClient(t), request)

			// Then there is one session more.
			require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
			assert.Equal(t, sessions+1, countRows(t, deployment, "transient.sessions"))
		})
	}
}

// The session a code step would replace may end first, e.g. from another
// browser, while this one still sends its cookie: the code signs in all the
// same.
func TestSessionSignInWithCodeOverEndedSession(t *testing.T) {
	t.Parallel()
	// Given a browser signed in as the member, where the administrator is asked
	// for a code, and the member's sessions end elsewhere.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	browser := deployment.Member(t)
	startCodeSignIn(t, api, browser, servertest.AdminEmail)
	_, err := deployment.DB.Exec(t.Context(), "DELETE FROM transient.sessions WHERE user_id = $1", memberID(t, deployment, servertest.MemberEmail))
	require.NoError(t, err)

	// When the administrator sends the code.
	status, body := sendRequest(t, browser, codeRequest(t, api, deployment.AdminCode(t)))

	// Then they are signed in.
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.Equal(t, servertest.AdminEmail, emailOf(t, api, browser))
}

// A sign-in that cannot end the session it replaces saves nothing and ends
// nothing, and the same step works at the next try.
func TestSessionSignInReplacedRollsBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name            string
		before, signsIn string
	}{
		{"at the password step", servertest.AdminEmail, servertest.MemberEmail},
		{"at the code step", servertest.MemberEmail, servertest.AdminEmail},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a browser signed in as c.before, a sign-in there one step
			// from its end, and a database that deletes no session.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			browser, tab := templateClient(t, deployment, c.before), templateClient(t, deployment, c.before)
			step := func() *http.Request { return signInRequest(t, api, c.signsIn, passwordOf(c.signsIn)) }
			if c.signsIn == servertest.AdminEmail {
				startCodeSignIn(t, api, browser, c.signsIn)
				code := deployment.AdminCode(t)
				step = func() *http.Request { return codeRequest(t, api, code) }
			}
			sessions := countRows(t, deployment, "transient.sessions")
			_, err := deployment.DB.Exec(t.Context(), refuseWrites+
				"CREATE TRIGGER refuse_write BEFORE DELETE ON transient.sessions FOR EACH ROW EXECUTE FUNCTION refuse_write()")
			require.NoError(t, err)

			// When the last step is sent.
			got := answerOf(t, browser, servertest.ExpectStatus(step(), http.StatusInternalServerError))

			// Then the browser is still signed in as it was, and no session is
			// new.
			require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
			assert.Equal(t, c.before, emailOf(t, api, browser))

			// And the same step signs in once the database lets it.
			_, err = deployment.DB.Exec(t.Context(), "DROP TRIGGER refuse_write ON transient.sessions")
			require.NoError(t, err)
			status, body := sendRequest(t, browser, step())
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			assertSessionRefused(t, answerOf(t, tab, currentRequest(t, api, http.MethodGet)))
		})
	}
}

// A member at [session.MaxSessions] who signs in over their own session makes
// the room with it: no other browser is signed out, and no line says that the
// cap ended one.
func TestSessionSignInOverOwnAtCap(t *testing.T) {
	t.Parallel()
	// Given a member at the cap, whose session in this browser is not the one
	// used longest ago, which the cap alone would end.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	browser, tab := deployment.Member(t), deployment.Member(t)
	member := memberID(t, deployment, servertest.MemberEmail)
	saveSessions(t, deployment, member, session.MaxSessions-rowsOf(t, deployment, "transient.sessions", member))
	deployment.Clock.Advance(time.Hour)
	require.Equal(t, servertest.MemberEmail, emailOf(t, api, browser))

	// When they sign in there again.
	status, body := postSignIn(t, api, browser, servertest.MemberEmail, servertest.MemberPassword)

	// Then the session there is replaced, and every other one stays.
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assertSessionRefused(t, answerOf(t, tab, currentRequest(t, api, http.MethodGet)))
	assert.Equal(t, session.MaxSessions, rowsOf(t, deployment, "transient.sessions", member))
	assert.NotContains(t, deployment.Logs(), "session cap reached")
}

// A member at [session.MaxSessions] who signs in over another member's
// session gets no room from it: their own session used longest ago ends too.
func TestSessionSignInOverAnotherAtCap(t *testing.T) {
	t.Parallel()
	// Given a member at the cap, and a browser signed in as the administrator.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	browser := deployment.Admin(t)
	member := memberID(t, deployment, servertest.MemberEmail)
	saveSessions(t, deployment, member, session.MaxSessions-rowsOf(t, deployment, "transient.sessions", member))

	// When the member signs in there.
	status, body := postSignIn(t, api, browser, servertest.MemberEmail, servertest.MemberPassword)

	// Then they hold the cap, and the log says that one of theirs ended.
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.Equal(t, session.MaxSessions, rowsOf(t, deployment, "transient.sessions", member))
	assert.Len(t, logLines(deployment.Logs(), `msg="session cap reached" user_id=`+strconv.FormatInt(member, 10)+` ended=1 `), 1)
}

// A code step that is refused signs no one in. A wrong code can be tried
// again on the same challenge, up to a limit; a challenge that can never
// complete is cleared from the browser, which starts again with the
// password. Only a wrong code counts as a guess.
func TestSessionSignInWithCodeRefused(t *testing.T) {
	t.Parallel()

	for _, c := range []struct {
		name string
		// code returns the code to send, after making it one that is not good
		// now.
		code func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) string
	}{
		{"an old code", func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) string {
			code := deployment.AdminCode(t)
			deployment.Clock.Advance(time.Hour)
			return code
		}},
		{"a code used for a sign-in", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) string {
			code, client := deployment.AdminCode(t), servertest.NewClient(t)
			startCodeSignIn(t, api, client, servertest.AdminEmail)
			status, body := sendRequest(t, client, codeRequest(t, api, code))
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			return code
		}},
		{"text that is no code", func(*testing.T, *servertest.Deployment, *servertest.Copy) string { return "no code at all" }},
	} {
		t.Run(c.name+" keeps the challenge", func(t *testing.T) {
			t.Parallel()
			// Given a proved password and a code that is not good now.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			code := c.code(t, deployment, api)
			client := servertest.NewClient(t)
			startCodeSignIn(t, api, client, servertest.AdminEmail)
			sessions := countRows(t, deployment, "transient.sessions")

			// When it is sent.
			got := answerOf(t, client, codeRequest(t, api, code))

			// Then the field is refused, the challenge kept and the guess
			// counted.
			require.Equal(t, http.StatusUnprocessableEntity, got.status, "body: %s", got.body)
			typ, location := problemOf(t, got.body)
			assert.Equal(t, invalidSignInCodeType, typ)
			assert.Equal(t, "body.code", location)
			assert.NotContains(t, string(got.body), code)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, 1, countRows(t, deployment, "transient.sign_in_challenges"))
			assert.Equal(t, 1, countAttempts(t, deployment, codeAttempts))
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
		})
	}

	for _, c := range []struct {
		name string
		// challenge returns the challenge cookie's value to send, empty for
		// none.
		challenge func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) string
		// left is how many challenges are saved afterwards: an expired one
		// stays for the member's next password step or the cleanup.
		left int
	}{
		{"used", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) string {
			client := servertest.NewClient(t)
			challenge := startCodeSignIn(t, api, client, servertest.AdminEmail)
			status, body := sendRequest(t, client, codeRequest(t, api, deployment.AdminCode(t)))
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			// The authenticator's next code, so only the challenge is wrong.
			deployment.Clock.Advance(time.Minute)
			return challenge
		}, 0},
		// 32 bytes, as a real one is.
		{"unknown", func(*testing.T, *servertest.Deployment, *servertest.Copy) string {
			return base64.RawURLEncoding.EncodeToString(make([]byte, 32))
		}, 0},
		{"malformed", func(*testing.T, *servertest.Deployment, *servertest.Copy) string { return "malformed" }, 0},
		{"missing", func(*testing.T, *servertest.Deployment, *servertest.Copy) string { return "" }, 0},
		{"expired", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) string {
			challenge := startCodeSignIn(t, api, servertest.NewClient(t), servertest.AdminEmail)
			var expiresAt time.Time
			require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT expires_at FROM transient.sign_in_challenges").Scan(&expiresAt))
			deployment.Clock.Advance(expiresAt.Sub(deployment.Clock.Now()))
			return challenge
		}, 1},
	} {
		t.Run("a challenge that is "+c.name+" is cleared", func(t *testing.T) {
			t.Parallel()
			// Given a challenge that is c.name, and a code that is right.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			challenge := c.challenge(t, deployment, api)
			request := codeRequest(t, api, deployment.AdminCode(t))
			if challenge != "" {
				request.AddCookie(&http.Cookie{Name: challengeCookieName, Value: challenge})
			}
			sessions := countRows(t, deployment, "transient.sessions")

			// When the code is sent.
			got := answerOf(t, servertest.NewClient(t), request)

			// Then the sign-in starts again, and no code was checked.
			assertChallengeRefused(t, got, http.StatusUnauthorized, challengeInvalidType)
			assert.Equal(t, c.left, countRows(t, deployment, "transient.sign_in_challenges"))
			assert.Zero(t, countAttempts(t, deployment, codeAttempts))
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
		})
	}

	// The last wrong code one challenge allows (session's
	// challengeFailureLimit).
	const challengeFailures = 5

	t.Run("the fifth wrong code deletes the challenge", func(t *testing.T) {
		t.Parallel()
		// Given a challenge with one wrong code left.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := servertest.NewClient(t)
		startCodeSignIn(t, api, client, servertest.AdminEmail)
		sendWrongCodes(t, api, client, challengeFailures-1)

		// When that one is sent.
		got := answerOf(t, client, codeRequest(t, api, "a wrong code"))

		// Then the sign-in starts again.
		assertChallengeRefused(t, got, http.StatusUnauthorized, challengeInvalidType)
		assert.Zero(t, countRows(t, deployment, "transient.sign_in_challenges"))
	})

	t.Run("a new challenge does not reset the limit on codes", func(t *testing.T) {
		t.Parallel()
		// Given an administrator whose wrong codes used up both a challenge
		// and the account's own limit (two-factor's shortLimit), and who
		// proved the password again.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := servertest.NewClient(t)
		startCodeSignIn(t, api, client, servertest.AdminEmail)
		sendWrongCodes(t, api, client, challengeFailures-1)
		last := answerOf(t, client, codeRequest(t, api, "a wrong code"))
		require.Equal(t, http.StatusUnauthorized, last.status, "body: %s", last.body)
		startCodeSignIn(t, api, client, servertest.AdminEmail)

		// When they send the right code.
		got := answerOf(t, client, codeRequest(t, api, deployment.AdminCode(t)))

		// Then it is refused until the wait the answer names is over.
		require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
		typ, _ := problemOf(t, got.body)
		assert.Equal(t, codeThrottledType, typ)
		assert.Empty(t, got.header.Values("Set-Cookie"), "the challenge can still complete")
		deployment.Clock.Advance(retryAfter(t, got.header))
		startCodeSignIn(t, api, client, servertest.AdminEmail)
		status, body := sendRequest(t, client, codeRequest(t, api, deployment.AdminCode(t)))
		assert.Equal(t, http.StatusCreated, status, "body: %s", body)
	})

	t.Run("the code that proved the authenticator", func(t *testing.T) {
		t.Parallel()
		// Given a member who has just finished an enrollment, and proved the
		// password while the authenticator still shows the same code.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
		secret, _ := enrollTOTP(t, deployment, api, deployment.Member(t), servertest.MemberPassword)
		client := servertest.NewClient(t)
		startCodeSignIn(t, api, client, servertest.MemberEmail)

		// When they send that code.
		status, body := sendRequest(t, client, codeRequest(t, api, deployment.AuthenticatorCode(t, secret)))

		// Then it was used already.
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
		typ, _ := problemOf(t, body)
		assert.Equal(t, invalidSignInCodeType, typ)
	})

	t.Run("two-factor turned off since the password", func(t *testing.T) {
		t.Parallel()
		// Given a challenge of an account whose authenticator is gone.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := servertest.NewClient(t)
		startCodeSignIn(t, api, client, servertest.AdminEmail)
		_, err := deployment.DB.Exec(t.Context(), "DELETE FROM user_totp WHERE user_id = $1", adminID(t, deployment))
		require.NoError(t, err)

		// When its code is sent.
		got := answerOf(t, client, codeRequest(t, api, deployment.AdminCode(t)))

		// Then the sign-in starts again, and no code was checked.
		assertChallengeRefused(t, got, http.StatusUnauthorized, challengeInvalidType)
		assert.Zero(t, countRows(t, deployment, "transient.sign_in_challenges"))
		assert.Zero(t, countAttempts(t, deployment, codeAttempts))
	})

	t.Run("an authenticator secret that cannot be read", func(t *testing.T) {
		t.Parallel()
		// Given a member who proved the password, and whose saved secret was
		// damaged.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
		secret, backupCodes := enrollTOTP(t, deployment, api, deployment.Member(t), servertest.MemberPassword)
		deployment.Clock.Advance(time.Minute)
		_, err := deployment.DB.Exec(t.Context(), "UPDATE user_totp SET secret_ciphertext = 'damaged' WHERE user_id = $1", memberID(t, deployment, servertest.MemberEmail))
		require.NoError(t, err)
		client := servertest.NewClient(t)
		startCodeSignIn(t, api, client, servertest.MemberEmail)

		// When they send the authenticator's code.
		request := codeRequest(t, api, deployment.AuthenticatorCode(t, secret))
		got := answerOf(t, client, servertest.ExpectStatus(request, http.StatusInternalServerError))

		// Then it is amplop's fault, not a guess, and a backup code, which
		// needs no secret, still signs in.
		require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
		assert.Zero(t, countAttempts(t, deployment, codeAttempts))
		status, body := sendRequest(t, client, codeRequest(t, api, backupCodes[0]))
		assert.Equal(t, http.StatusCreated, status, "body: %s", body)
	})

	for name, input := range map[string]string{"no code": `{}`, "a code of the wrong type": `{"code":123456}`} {
		t.Run(name+" is refused as input", func(t *testing.T) {
			t.Parallel()
			// Given a proved password.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			client := servertest.NewClient(t)
			startCodeSignIn(t, api, client, servertest.AdminEmail)

			// When the body is no code step's.
			status, body := sendJSON(t, client, http.MethodPost, api.URL.JoinPath("/api/v0/sessions/totp").String(), input)

			// Then it is refused without its value, and checks nothing.
			require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, validationType, typ)
			assert.NotContains(t, string(body), "123456")
			assert.Equal(t, 1, countRows(t, deployment, "transient.sign_in_challenges"))
			assert.Zero(t, countAttempts(t, deployment, codeAttempts))
		})
	}
}

// A code step waits for a change that holds the member's row. When that one
// ended the sign-in, the code was never checked, so it counts no guess.
func TestSessionSignInWithCodeWaitsForMember(t *testing.T) {
	t.Parallel()
	// Given an administrator who proved the password, and whose row another
	// transaction holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)
	startCodeSignIn(t, api, client, servertest.AdminEmail)
	admin := adminID(t, deployment)
	sessions := countRows(t, deployment, "transient.sessions")
	holder := takeLocks(t, deployment, lockAccount, admin)

	// When they send the code, and the holder ends the sign-in meanwhile.
	var got awayAnswer
	sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, client, codeRequest(t, api, deployment.AdminCode(t))),
		"the code step did not wait for the member's row")
	_, err := holder.Exec(t.Context(), "DELETE FROM transient.sign_in_challenges WHERE user_id = $1", admin)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, sent, "the code step did not end"))

	// Then the sign-in starts again.
	assertChallengeRefused(t, got, http.StatusUnauthorized, challengeInvalidType)
	assert.Zero(t, countAttempts(t, deployment, codeAttempts))
	assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
}

// A code step that fails at any write from clearing its attempt on, or only
// at its commit, uses nothing up: the same code on the same challenge then
// signs in. The code was right, so it counts as no guess.
func TestSessionSignInWithCodeRollsBack(t *testing.T) {
	t.Parallel()
	const allowSessions = "DROP TRIGGER refuse_write ON transient.sessions"
	// In the order the code step writes. All but the first are refused on
	// another table than the attempt's, so it can be given back afterwards.
	triggers := map[string]struct {
		refuse, allow string
		// counts is whether the count of attempts shows anything: a trigger
		// that refuses to give the attempt back keeps it whatever amplop
		// does.
		counts bool
	}{
		"attempt not given back": {codeAttempts.refuseDelete(), codeAttempts.allowWrites(), false},
		"sessions not deleted":   {"CREATE TRIGGER refuse_write BEFORE DELETE ON transient.sessions FOR EACH ROW EXECUTE FUNCTION refuse_write()", allowSessions, true},
		"session not saved":      {"CREATE TRIGGER refuse_write BEFORE INSERT ON transient.sessions FOR EACH ROW EXECUTE FUNCTION refuse_write()", allowSessions, true},
		"commit refused":         {"CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON transient.sessions DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()", allowSessions, true},
	}
	codes := map[string]func(t *testing.T, deployment *servertest.Deployment, secret string, backupCodes []string) string{
		"authenticator code": func(t *testing.T, deployment *servertest.Deployment, secret string, _ []string) string {
			return deployment.AuthenticatorCode(t, secret)
		},
		"backup code": func(_ *testing.T, _ *servertest.Deployment, _ string, backupCodes []string) string {
			return backupCodes[0]
		},
	}

	for failure, trigger := range triggers {
		for kind, code := range codes {
			t.Run(failure+", "+kind, func(t *testing.T) {
				t.Parallel()
				// Given a member with expired sessions who proved the password,
				// and a database that refuses the code step's end.
				deployment := servertest.NewDeployment(t, servertest.Options{})
				api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
				member := memberID(t, deployment, servertest.MemberEmail)
				secret, backupCodes := enrollTOTP(t, deployment, api, deployment.Member(t), servertest.MemberPassword)
				deployment.Clock.Advance(time.Minute)
				client := servertest.NewClient(t)
				startCodeSignIn(t, api, client, servertest.MemberEmail)
				right := code(t, deployment, secret, backupCodes)
				saveExpiredSessions(t, deployment, member)
				sessions := countRows(t, deployment, "transient.sessions")
				_, err := deployment.DB.Exec(t.Context(), refuseWrites+trigger.refuse)
				require.NoError(t, err)

				// When they send the right code.
				got := answerOf(t, client, servertest.ExpectStatus(codeRequest(t, api, right), http.StatusInternalServerError))

				// Then no one is signed in, and no guess counts.
				require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
				assert.NotContains(t, string(got.body), "write refused")
				assert.Empty(t, got.header.Values("Set-Cookie"))
				assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
				if trigger.counts {
					assert.Zero(t, countAttempts(t, deployment, codeAttempts))
				}
				assert.Equal(t, len(backupCodes), rowsOf(t, deployment, "totp_backup_codes", member))

				// And the same code signs in once the database lets it.
				_, err = deployment.DB.Exec(t.Context(), trigger.allow)
				require.NoError(t, err)
				status, body := sendRequest(t, client, codeRequest(t, api, right))
				assert.Equal(t, http.StatusCreated, status, "body: %s", body)
			})
		}
	}
}

// Failed sign-ins are limited for one email from one client, and for one
// client whatever the email, setup's attempts included. A sign-in over a
// limit is refused before its password is checked. [TestAttemptLimits] holds
// for how long.
func TestSessionSignInThrottled(t *testing.T) {
	t.Parallel()
	// The failures one client may have in all: session's clientLimit.
	const clientFailures = 50

	t.Run("one email from one client", func(t *testing.T) {
		t.Parallel()
		// Given as many failures as a member may have from this client.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := servertest.NewClient(t)
		saveSignInFailures(t, deployment, servertest.MemberEmail, visitorClient, pairFailures, deployment.Clock.Now())

		// When they sign in with the right password, their email in another
		// case.
		got := answerOf(t, client, signInRequest(t, api, strings.ToUpper(servertest.MemberEmail), servertest.MemberPassword))

		// Then it is refused, and counts as no further failure, and another
		// email from the client still signs in.
		require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
		typ, _ := problemOf(t, got.body)
		assert.Equal(t, signInThrottledType, typ)
		assert.Empty(t, got.header.Values("Set-Cookie"))
		assert.Equal(t, pairFailures, countAttempts(t, deployment, signInAttempts))
		status, body := postSignIn(t, api, client, servertest.AdminEmail, servertest.AdminPassword)
		assert.Equal(t, http.StatusCreated, status, "body: %s", body)
	})

	t.Run("one email from another client", func(t *testing.T) {
		t.Parallel()
		// Given the same failures from another client.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		saveSignInFailures(t, deployment, servertest.MemberEmail, otherClient, pairFailures, deployment.Clock.Now())

		// When the member signs in from this one.
		status, body := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, servertest.MemberPassword)

		// Then a stranger's failures do not lock them out.
		assert.Equal(t, http.StatusCreated, status, "body: %s", body)
	})

	t.Run("one client, any email and setup", func(t *testing.T) {
		t.Parallel()
		// Given the client's failures for many emails and at setup, one
		// short of its limit, and none for the member.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := servertest.NewClient(t)
		for i := range clientFailures - 2 {
			saveSignInFailures(t, deployment, "visitor"+strconv.Itoa(i)+"@example.org", visitorClient, 1, deployment.Clock.Now())
		}
		saveSignInFailures(t, deployment, "", visitorClient, 1, deployment.Clock.Now())
		status, body := postSignIn(t, api, client, servertest.MemberEmail, servertest.MemberPassword)
		require.Equal(t, http.StatusCreated, status, "one short of the limit; body: %s", body)
		saveSignInFailures(t, deployment, "", visitorClient, 1, deployment.Clock.Now())

		// When the member signs in at the limit.
		status, body = postSignIn(t, api, client, servertest.MemberEmail, servertest.MemberPassword)

		// Then the client is refused.
		require.Equal(t, http.StatusTooManyRequests, status, "body: %s", body)
		typ, _ := problemOf(t, body)
		assert.Equal(t, signInThrottledType, typ)
	})

	t.Run("no password is checked", func(t *testing.T) {
		t.Parallel()
		// Given a member at the limit whose saved hash is damaged, which a
		// check of the password would answer as a server error.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET password_hash = 'damaged' WHERE email = $1", servertest.MemberEmail)
		require.NoError(t, err)
		saveSignInFailures(t, deployment, servertest.MemberEmail, visitorClient, pairFailures, deployment.Clock.Now())

		// When they sign in.
		status, body := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, servertest.MemberPassword)

		// Then the limit answers.
		assert.Equal(t, http.StatusTooManyRequests, status, "body: %s", body)
	})
}

// Only someone who knows a deactivated member's password learns that the
// account is deactivated, and it signs no one in. Once reactivated, the
// member signs in as before.
func TestSessionSignInDeactivated(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		given func(t *testing.T, deployment *servertest.Deployment)
		after string
	}{
		{"without two-factor", func(*testing.T, *servertest.Deployment) {}, signInCompleteBody},
		{"with two-factor", func(t *testing.T, deployment *servertest.Deployment) {
			saveFactor(t, deployment, memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now())
		}, signInCodeBody},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a deactivated member.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin, member := deployment.Admin(t), memberID(t, deployment, servertest.MemberEmail)
			c.given(t, deployment)
			status, body := changeMember(t, api, admin, member, "deactivate")
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			client := servertest.NewClient(t)

			// When they sign in with a wrong password, then the right one.
			wrong := answerOf(t, client, signInRequest(t, api, servertest.MemberEmail, "a wrong password"))
			right := answerOf(t, client, signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword))

			// Then only the right one learns the status.
			require.Equal(t, http.StatusUnauthorized, wrong.status, "body: %s", wrong.body)
			typ, _ := problemOf(t, wrong.body)
			assert.Equal(t, invalidCredentialsType, typ)
			require.Equal(t, http.StatusForbidden, right.status, "body: %s", right.body)
			typ, _ = problemOf(t, right.body)
			assert.Equal(t, accountDeactivatedType, typ)

			// And neither signs in, and only the wrong one counts.
			assert.Empty(t, right.header.Values("Set-Cookie"))
			assert.Zero(t, rowsOf(t, deployment, "transient.sessions", member))
			assert.Zero(t, countRows(t, deployment, "transient.sign_in_challenges"))
			assert.Equal(t, 1, countAttempts(t, deployment, signInAttempts))

			// And a reactivated member signs in as before.
			status, body = changeMember(t, api, admin, member, "reactivate")
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			status, body = postSignIn(t, api, client, servertest.MemberEmail, servertest.MemberPassword)
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			assert.JSONEq(t, c.after, string(body))
		})
	}
}

// The password is checked before the member's row is locked, so a change
// may come between: the sign-in waits for it, then decides from what it
// left. A password replaced meanwhile proves nothing, not even that the
// account is deactivated. No such sign-in is a failure to count: its
// password was right when it was checked.
func TestSessionSignInWaitsForMember(t *testing.T) {
	t.Parallel()
	const (
		// Any other account's hash is one this password does not match.
		replaceHash = "UPDATE users SET password_hash = (SELECT password_hash FROM users WHERE role = 'admin') WHERE id = $1"
		deactivate  = "UPDATE users SET deactivated_at = created_at WHERE id = $1"
	)
	for _, c := range []struct {
		name string
		// started is whether the member started to set up an authenticator,
		// and confirmed whether they finished.
		started, confirmed bool
		meanwhile          []string
		status             int
		problem            string
	}{
		{name: "password replaced", meanwhile: []string{replaceHash}, status: http.StatusUnauthorized, problem: invalidCredentialsType},
		{name: "password replaced, with two-factor", started: true, confirmed: true, meanwhile: []string{replaceHash}, status: http.StatusUnauthorized, problem: invalidCredentialsType},
		{name: "deactivated", meanwhile: []string{deactivate}, status: http.StatusForbidden, problem: accountDeactivatedType},
		{name: "deactivated and password replaced", meanwhile: []string{deactivate, replaceHash}, status: http.StatusUnauthorized, problem: invalidCredentialsType},
		{name: "two-factor turned on", started: true, meanwhile: []string{"UPDATE user_totp SET confirmed_at = started_at WHERE user_id = $1"}, status: http.StatusCreated},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member whose row another transaction holds.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			member := memberID(t, deployment, servertest.MemberEmail)
			if c.started {
				saveFactor(t, deployment, member, deployment.Clock.Now())
			}
			if c.started && !c.confirmed {
				_, err := deployment.DB.Exec(t.Context(), "UPDATE user_totp SET confirmed_at = NULL WHERE user_id = $1", member)
				require.NoError(t, err)
			}
			sessions := countRows(t, deployment, "transient.sessions")
			holder := takeLocks(t, deployment, lockAccount, member)

			// When the member signs in, and the holder changes the account
			// meanwhile.
			var got awayAnswer
			signedIn := postgrestest.Blocked(t, deployment.DB,
				sendInto(&got, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)),
				"the sign-in did not wait for the member's row")
			for _, change := range c.meanwhile {
				_, err := holder.Exec(t.Context(), change, member)
				require.NoError(t, err)
			}
			require.NoError(t, holder.Commit(t.Context()))
			require.NoError(t, postgrestest.Receive(t, signedIn, "the sign-in did not end"))

			// Then the change decides, and there is no session.
			require.Equal(t, c.status, got.status, "body: %s", got.body)
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
			assert.Zero(t, countAttempts(t, deployment, signInAttempts))
			if c.problem == "" {
				assert.JSONEq(t, signInCodeBody, string(got.body))
				return
			}
			typ, _ := problemOf(t, got.body)
			assert.Equal(t, c.problem, typ)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Zero(t, countRows(t, deployment, "transient.sign_in_challenges"))
		})
	}
}

// A challenge outlives a deactivation only when that was written straight
// to the database. While it is in time its password step still counts, so
// the code step may say that the account is deactivated; the challenge can
// never complete and goes. Once it has expired, nothing is told.
func TestSessionSignInWithCodeDeactivated(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		expired bool
		status  int
		problem string
		left    int
	}{
		{"a challenge in time", false, http.StatusForbidden, accountDeactivatedType, 0},
		{"an expired challenge", true, http.StatusUnauthorized, challengeInvalidType, 1},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an administrator who proved the password and was then
			// deactivated in the database.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			challenge := startCodeSignIn(t, api, servertest.NewClient(t), servertest.AdminEmail)
			_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE id = $2", deployment.Clock.Now(), adminID(t, deployment))
			require.NoError(t, err)
			if c.expired {
				// Longer than session's challengeLifetime.
				deployment.Clock.Advance(time.Hour)
			}
			sessions := countRows(t, deployment, "transient.sessions")
			request := codeRequest(t, api, deployment.AdminCode(t))
			request.AddCookie(&http.Cookie{Name: challengeCookieName, Value: challenge})

			// When they send the code.
			got := answerOf(t, servertest.NewClient(t), request)

			// Then the answer is c's, and no code was checked.
			assertChallengeRefused(t, got, c.status, c.problem)
			assert.Equal(t, c.left, countRows(t, deployment, "transient.sign_in_challenges"))
			assert.Zero(t, countAttempts(t, deployment, codeAttempts))
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
		})
	}
}

// The rules for a new password do not apply to a sign-in: any text up to
// the contract's length is checked as a password. No refused input is
// repeated.
func TestSessionSignInInput(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	// The most characters the contract takes (createSession's password
	// maxLength).
	const longest = 128

	for _, c := range []struct {
		name, email, password string
		status                int
		problem               string
	}{
		// The length counts characters, not the four bytes each of these has.
		{"the longest password is checked", servertest.MemberEmail, strings.Repeat("\U0001f512", longest), http.StatusUnauthorized, invalidCredentialsType},
		{"a longer one is refused as input", servertest.MemberEmail, strings.Repeat("p", longest+1), http.StatusUnprocessableEntity, validationType},
		{"an empty password is checked", servertest.MemberEmail, "", http.StatusUnauthorized, invalidCredentialsType},
		{"a short password is checked", servertest.MemberEmail, "short", http.StatusUnauthorized, invalidCredentialsType},
		{"text that is no email is refused as input", "someone-without-a-domain", servertest.MemberPassword, http.StatusUnprocessableEntity, validationType},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given c's email and password.

			// When they are sent as a sign-in.
			status, body := postSignIn(t, api, servertest.NewClient(t), c.email, c.password)

			// Then the answer is c's and repeats neither.
			require.Equal(t, c.status, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, c.problem, typ)
			assert.NotContains(t, string(body), c.email)
			if c.password != "" {
				assert.NotContains(t, string(body), c.password)
			}
		})
	}

	t.Run("a missing password is refused as input", func(t *testing.T) {
		// Given an email alone.
		input := `{"email":"` + servertest.MemberEmail + `"}`

		// When it is sent as a sign-in.
		status, body := sendJSON(t, servertest.NewClient(t), http.MethodPost, api.URL.JoinPath("/api/v0/sessions").String(), input)

		// Then it is refused.
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
		typ, _ := problemOf(t, body)
		assert.Equal(t, validationType, typ)
	})
}

// Neither the log nor an answer's body holds an email, a password, a
// sign-in code or a cookie's secret, whether the sign-in is refused or
// accepted. A refused one sets no cookie.
func TestSessionSignInSecretsNotLogged(t *testing.T) {
	t.Parallel()
	// Given an administrator with two-factor authentication.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)

	// When they sign in, mistyping the password and the code once.
	refusedPassword := answerOf(t, client, signInRequest(t, api, servertest.AdminEmail, "a mistyped password"))
	password := answerOf(t, client, signInRequest(t, api, servertest.AdminEmail, servertest.AdminPassword))
	refusedCode := answerOf(t, client, codeRequest(t, api, "a mistyped code"))
	code := answerOf(t, client, codeRequest(t, api, deployment.AdminCode(t)))

	// Then nothing private of the four requests is anywhere but in a cookie.
	require.Equal(t, []int{http.StatusUnauthorized, http.StatusCreated, http.StatusUnprocessableEntity, http.StatusCreated},
		[]int{refusedPassword.status, password.status, refusedCode.status, code.status})
	assert.Empty(t, refusedPassword.header.Values("Set-Cookie"))
	bodies := string(refusedPassword.body) + string(password.body) + string(refusedCode.body) + string(code.body)
	for name, secret := range map[string]string{
		"the email":             servertest.AdminEmail,
		"the mistyped password": "a mistyped password",
		"the password":          servertest.AdminPassword,
		"the mistyped code":     "a mistyped code",
		"the challenge":         setCookieOf(t, password.header, challengeCookieName).Value,
		"the session":           setCookieOf(t, code.header, sessionCookieName).Value,
	} {
		assert.NotContains(t, deployment.Logs(), secret, name)
		assert.NotContains(t, bodies, secret, name)
	}
}

// An email typed in another case, with spaces around it, signs in to its
// account.
func TestSessionSignInEmail(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)

	status, body := postSignIn(t, api, client, " \tMEMBER@Example.COM\t", servertest.MemberPassword)

	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	var current struct{ Data struct{ Email string } }
	getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	assert.Equal(t, servertest.MemberEmail, current.Data.Email)
}

// A wrong password and an unknown email get the same answer, so it does not
// tell whether an account exists. A password counts as typed.
func TestSessionSignInRefused(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)
	wantStatus, want := postSignIn(t, api, client, servertest.MemberEmail, "a wrong password")
	require.Equal(t, http.StatusUnauthorized, wantStatus, "body: %s", want)
	var problem struct{ Type string }
	require.NoError(t, json.Unmarshal(want, &problem))
	require.Equal(t, invalidCredentialsType, problem.Type)
	cases := map[string]struct{ email, password string }{
		"a password with a space added": {servertest.MemberEmail, servertest.MemberPassword + " "},
		"an unknown email":              {"nobody@example.com", servertest.MemberPassword},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			status, body := postSignIn(t, api, client, c.email, c.password)

			assert.Equal(t, wantStatus, status)
			assert.JSONEq(t, string(want), string(body))
		})
	}
}

// The password of account's dummy hash, which an unknown email is checked
// against, is refused like any other and counts toward the sign-in limit,
// so it cannot be tried without end.
func TestSessionSignInDummyPassword(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)

	// The test's clock stands still, so no failure leaves the window.
	for range pairFailures {
		status, body := postSignIn(t, api, client, "nobody@example.com", "amplop dummy password")
		require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
	}

	status, body := postSignIn(t, api, client, "nobody@example.com", "amplop dummy password")

	// A wider limit refuses later too, so the 429 must come right here.
	require.Equal(t, http.StatusTooManyRequests, status, "body: %s", body)
}

// An email the contract's format lets through but amplop's own check
// refuses, e.g. one with a zero-width space, is refused at its field.
func TestSessionSignInInvalidEmail(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})

	status, body := postSignIn(t, api, deployment.Client, "member\u200b@example.com", servertest.MemberPassword)

	require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
	var problem struct {
		Type   string
		Errors []struct{ Location, Message string }
	}
	require.NoError(t, json.Unmarshal(body, &problem))
	assert.Equal(t, "/api/v0/problems/validation-error", problem.Type)
	assert.Equal(t, []struct{ Location, Message string }{
		{"body.email", "Enter an email address, like name@example.com."},
	}, problem.Errors)
	assert.Zero(t, countAttempts(t, deployment, signInAttempts), "a refused email reserves no attempt")
}

// A sign-in checks its password in the memory the copy's settings give it:
// on a copy with too little for any hash, a right password is not checked.
func TestSessionSignInHashMemory(t *testing.T) {
	t.Parallel()
	// Given a copy with too little memory for any password hash.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{HashMemory: 1})

	// When a member signs in with the right password.
	request := signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)
	status, body := sendRequest(t, servertest.NewClient(t), servertest.ExpectStatus(request, http.StatusInternalServerError))

	// Then the check is refused for its memory.
	require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
	assert.Contains(t, api.Logs(), `err="invalid password hash"`)
}

// Hashes of [servertest.MemberPassword] and [servertest.AdminPassword] at
// costs passwordhash accepts and amplop never saves: ten passes over 64
// MiB, about seventeen times its own work and half of what all hashes at
// once may hold, and the least Argon2 allows.
const (
	slowMemberHash = "$argon2id$v=19$m=65536,t=10,p=1$YSBzbG93IGhhc2ggc2FsdA$0cuelaz+O9m85w3rNnkc7U0tm09zGHiwPTqwrAhTji8"
	fastAdminHash  = "$argon2id$v=19$m=8,t=1,p=1$YSBmYXN0IGhhc2ggc2FsdA$2Odl/tDpA4nJOxRfDFFqLSeP2MhTs8APFlX7XkIfUkc"
)

// Waits for a sign-in whose client left, which only the log shows the end
// of; the bound only decides how long a failing test takes to say so.
const (
	signInWait = time.Minute
	signInPoll = 5 * time.Millisecond
)

// Only a wrong password counts as a failed sign-in. One that amplop could
// not check, or whose password was right, gives its attempt back however
// the request ended, so a fault on amplop's side locks no one out.
func TestSessionSignInUnchecked(t *testing.T) {
	t.Parallel()
	const damageHash = "UPDATE users SET password_hash = 'damaged' WHERE email = $1"

	t.Run("a saved password that cannot be read", func(t *testing.T) {
		t.Parallel()
		// Given a member whose damaged hash failed more sign-ins than one
		// email may fail from one client, and was then repaired.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := servertest.NewClient(t)
		var hash string
		require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT password_hash FROM users WHERE email = $1", servertest.MemberEmail).Scan(&hash))
		_, err := deployment.DB.Exec(t.Context(), damageHash, servertest.MemberEmail)
		require.NoError(t, err)
		for range pairFailures + 1 {
			request := servertest.ExpectStatus(signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword), http.StatusInternalServerError)
			status, body := sendRequest(t, client, request)
			require.Equal(t, http.StatusInternalServerError, status, "a server error, not a wrong password; body: %s", body)
			typ, _ := problemOf(t, body)
			require.Equal(t, "/api/v0/problems/internal-error", typ)
		}
		_, err = deployment.DB.Exec(t.Context(), "UPDATE users SET password_hash = $1 WHERE email = $2", hash, servertest.MemberEmail)
		require.NoError(t, err)

		// When they sign in.
		status, body := postSignIn(t, api, client, servertest.MemberEmail, servertest.MemberPassword)

		// Then nothing counted against them.
		assert.Equal(t, http.StatusCreated, status, "body: %s", body)
		assert.Zero(t, countAttempts(t, deployment, signInAttempts))
	})

	t.Run("a request that ended before the check", func(t *testing.T) {
		t.Parallel()
		// Given a sign-in that waits to read the accounts, which it does once
		// its attempt is reserved.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		takeLocks(t, deployment, "LOCK TABLE users IN ACCESS EXCLUSIVE MODE")
		request, leave := context.WithCancel(t.Context())
		defer leave()
		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword).WithContext(request)),
			"the sign-in did not wait for the accounts")
		require.Equal(t, 1, countAttempts(t, deployment, signInAttempts))

		// When its client leaves.
		leave()
		require.ErrorIs(t, postgrestest.Receive(t, sent, "the client did not leave"), context.Canceled)

		// Then the attempt is given back though the request has ended.
		waitForSignIns(t, api, 1)
		assert.Zero(t, countAttempts(t, deployment, signInAttempts))
	})

	t.Run("a right password whose client left meanwhile", func(t *testing.T) {
		t.Parallel()
		// Given a member whose saved hash takes long to check, a sign-in that
		// waits to read it, and an administrator whose hash takes no time.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET password_hash = CASE role WHEN 'admin' THEN $1 ELSE $2 END", fastAdminHash, slowMemberHash)
		require.NoError(t, err)
		holder := takeLocks(t, deployment, "LOCK TABLE users IN ACCESS EXCLUSIVE MODE")
		request, leave := context.WithCancel(t.Context())
		defer leave()
		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword).WithContext(request)),
			"the sign-in did not wait for the accounts")

		// When it reads the hash, and the client leaves during the check.
		// Checks take their memory in the order they ask for it, so once the
		// administrator's sign-in, sent later, has ended, this one's check has
		// begun.
		require.NoError(t, holder.Rollback(t.Context()))
		status, body := postSignIn(t, api, servertest.NewClient(t), servertest.AdminEmail, servertest.AdminPassword)
		require.Equal(t, http.StatusCreated, status, "body: %s", body)
		leave()
		// Its answer is lost, unless the check ended first. That happens on a
		// single processor, which the check keeps busy, and shows nothing.
		if err := postgrestest.Receive(t, sent, "the client did not leave"); err != nil {
			require.ErrorIs(t, err, context.Canceled)
		}

		// Then the attempt is gone once the server is done with both
		// sign-ins: the password was right.
		waitForSignIns(t, api, 2)
		assert.Zero(t, countAttempts(t, deployment, signInAttempts))
	})

	t.Run("an attempt that cannot be given back", func(t *testing.T) {
		t.Parallel()
		// Given a member whose hash is damaged, and a database that deletes
		// no attempt.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		_, err := deployment.DB.Exec(t.Context(), damageHash, servertest.MemberEmail)
		require.NoError(t, err)
		_, err = deployment.DB.Exec(t.Context(), refuseWrites+signInAttempts.refuseDelete())
		require.NoError(t, err)

		// When they sign in.
		request := servertest.ExpectStatus(signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword), http.StatusInternalServerError)
		status, body := sendRequest(t, servertest.NewClient(t), request)

		// Then the first fault is the one reported, the other is a warning,
		// and the attempt counts until it leaves the window.
		require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
		assert.Contains(t, deployment.Logs(), `level=WARN msg="sign-in attempt not released"`)
		assert.Contains(t, deployment.Logs(), `err="invalid password hash"`)
		assert.Equal(t, 1, countAttempts(t, deployment, signInAttempts))
	})
}

// A database that fails the account's read fails the sign-in as a server
// error, not as a wrong password.
func TestSessionSignInDatabaseError(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE users RENAME COLUMN password_hash TO password_hash_gone")
	require.NoError(t, err)

	request := servertest.ExpectStatus(signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword), http.StatusInternalServerError)

	status, body := sendRequest(t, deployment.Client, request)

	require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
}

// waitForSignIns waits until api is done with n sign-ins, each of which
// logs its request once it has ended.
func waitForSignIns(t *testing.T, api *servertest.Copy, n int) {
	t.Helper()
	require.Eventually(t, func() bool {
		return strings.Count(api.Logs(), "msg=request method=POST path=/api/v0/sessions ") == n
	}, signInWait, signInPoll, "the sign-in did not end")
}

// postSignIn sends email and password to api's sign-in with client, as the
// web app does, and returns the answer's status and body.
func postSignIn(t *testing.T, api *servertest.Copy, client *http.Client, email, password string) (int, []byte) {
	t.Helper()
	return sendRequest(t, client, signInRequest(t, api, email, password))
}

// signInRequest returns a request to api's sign-in with email and
// password.
func signInRequest(t *testing.T, api *servertest.Copy, email, password string) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, api.URL.JoinPath("/api/v0/sessions").String(), bytes.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	return request
}

// passwordOf returns the password of the account with email, the
// template's or [adminWithoutTOTP]'s.
func passwordOf(email string) string {
	switch email {
	case servertest.AdminEmail:
		return servertest.AdminPassword
	case firstAdminEmail:
		return firstAdminPassword
	}
	return servertest.MemberPassword
}

// templateClient returns a new client signed in as the template's account with
// email. Two of them hold the same session, as two tabs of one browser do.
func templateClient(t *testing.T, deployment *servertest.Deployment, email string) *http.Client {
	t.Helper()
	if email == servertest.AdminEmail {
		return deployment.Admin(t)
	}
	return deployment.Member(t)
}

// emailOf returns the email of the account client is signed in to.
func emailOf(t *testing.T, api *servertest.Copy, client *http.Client) string {
	t.Helper()
	var current struct{ Data struct{ Email string } }
	getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	return current.Data.Email
}

// codeRequest returns a request to api's sign-in with code, the second
// step of a sign-in. The client's challenge cookie says whose.
func codeRequest(t *testing.T, api *servertest.Copy, code string) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]string{"code": code})
	require.NoError(t, err)
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath("/api/v0/sessions/totp").String(), string(body))
}

// startCodeSignIn proves the password of the account with email through
// api, which has two-factor authentication, so client keeps a challenge,
// and returns the challenge's secret. [passwordOf] must know the account.
func startCodeSignIn(t *testing.T, api *servertest.Copy, client *http.Client, email string) string {
	t.Helper()
	got := answerOf(t, client, signInRequest(t, api, email, passwordOf(email)))
	require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
	require.JSONEq(t, signInCodeBody, string(got.body))
	return setCookieOf(t, got.header, challengeCookieName).Value
}

// sendWrongCodes sends n wrong codes for client's challenge to api, each of
// which must leave the challenge for another try.
func sendWrongCodes(t *testing.T, api *servertest.Copy, client *http.Client, n int) {
	t.Helper()
	for range n {
		status, body := sendRequest(t, client, codeRequest(t, api, "a wrong code"))
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
	}
}

// assertChallengeRefused checks that got refuses a code step with status
// and the problem type problem, and clears the browser's challenge.
func assertChallengeRefused(t *testing.T, got awayAnswer, status int, problem string) {
	t.Helper()
	require.Equal(t, status, got.status, "body: %s", got.body)
	typ, _ := problemOf(t, got.body)
	assert.Equal(t, problem, typ)
	assertClearsCookie(t, got.header, challengeCookieName)
	assert.Len(t, got.header.Values("Set-Cookie"), 1)
}

// saveSessions saves n live sessions of user, signed in to and last used
// now. Real sign-ins would each hash a password.
func saveSessions(t testing.TB, deployment *servertest.Deployment, user int64, n int) {
	t.Helper()
	now := deployment.Clock.Now()
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at)
		SELECT sha256(('live' || $1::bigint || '-' || n)::bytea), $1, $2, $2, $3 FROM generate_series(1, $4) n`, user, now, now.AddDate(0, 0, 30), n)
	require.NoError(t, err)
}

// saveFactor saves a confirmed authenticator for user at at, whose made-up
// secret no code matches.
func saveFactor(t *testing.T, deployment *servertest.Deployment, user int64, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(),
		"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, $2, gen_random_uuid())", user, at)
	require.NoError(t, err)
}
