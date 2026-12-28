package apitests

import (
	"encoding/base64"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/server/servertest"
)

// unauthenticatedType is the problem of a request with no valid session.
const unauthenticatedType = "/api/v0/problems/unauthenticated"

// A session answers who is signed in, as the account is now, and nothing
// else about them; asking sets no cookie.
func TestSessionCurrent(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// change is run on the member's account after they signed in, empty
		// for none.
		change string
		want   string
	}{
		{"a member", "", `{"data":{"email":"member@example.com","role":"member","totpRequired":false,"emailVerified":true}}`},
		{"a member made administrator since", "UPDATE users SET role = 'admin', email_verified_at = NULL WHERE id = $1",
			`{"data":{"email":"member@example.com","role":"admin","totpRequired":true,"emailVerified":false}}`},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a signed-in member whose account is c.name.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			client := deployment.Member(t)
			if c.change != "" {
				_, err := deployment.DB.Exec(t.Context(), c.change, memberID(t, deployment, servertest.MemberEmail))
				require.NoError(t, err)
			}

			// When they ask who is signed in.
			got := answerOf(t, client, currentRequest(t, api, http.MethodGet))

			// Then the answer is the account as it is now.
			require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
			assert.JSONEq(t, c.want, string(got.body))
			assert.Empty(t, got.header.Values("Set-Cookie"))
		})
	}

	t.Run("a member with two-factor", func(t *testing.T) {
		t.Parallel()
		// Given a signed-in member with a confirmed authenticator.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := deployment.Member(t)
		saveFactor(t, deployment, memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now())

		// When they use an operation only a member may.
		status, body := sendJSON(t, client, http.MethodGet, api.URL.JoinPath("/api/v0/sessions").String(), "")

		// Then they still have a member's access.
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
	})
}

// A session ends at its expiry, however recently it was used, and once
// nobody has used it for too long: the browser is told to sign in again.
// The check writes nothing: the member's next sign-in or the cleanup deletes
// the session.
func TestSessionCurrentExpired(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// end moves the clock to the session's end.
		end func(t *testing.T, deployment *servertest.Deployment, member int64)
	}{
		{"unused for too long", func(t *testing.T, deployment *servertest.Deployment, member int64) {
			saved := newestSession(t, deployment, member)
			// A session ends after seven days without use (session's
			// idleTimeout), long before its expiry.
			end := saved.LastUsedAt.AddDate(0, 0, 7)
			require.True(t, end.Before(saved.ExpiresAt))
			deployment.Clock.Advance(end.Sub(deployment.Clock.Now()))
		}},
		{"at its expiry, in use until then", func(t *testing.T, deployment *servertest.Deployment, member int64) {
			saved := newestSession(t, deployment, member)
			_, err := deployment.DB.Exec(t.Context(), "UPDATE transient.sessions SET last_used_at = $1 WHERE user_id = $2", saved.ExpiresAt.Add(-time.Second), member)
			require.NoError(t, err)
			deployment.Clock.Advance(saved.ExpiresAt.Sub(deployment.Clock.Now()))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member's session that has just ended.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			member := memberID(t, deployment, servertest.MemberEmail)
			c.end(t, deployment, member)
			before := newestSession(t, deployment, member)

			// When its browser asks who is signed in.
			got := answerOf(t, deployment.Member(t), currentRequest(t, api, http.MethodGet))

			// Then no one is, and the session's row stays as it was.
			assertSessionRefused(t, got)
			assert.Equal(t, before, newestSession(t, deployment, member))
		})
	}
}

// A request saves when its session was last used, but not again within
// [session.TouchInterval] of the last time. Use never moves the session's
// expiry.
func TestSessionCurrentLastUse(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		after time.Duration
		saved bool
	}{
		{"not again within the interval", session.TouchInterval - time.Second, false},
		{"again once it has passed", session.TouchInterval, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member's session last used c.after ago.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			member := memberID(t, deployment, servertest.MemberEmail)
			before := newestSession(t, deployment, member)
			deployment.Clock.Advance(before.LastUsedAt.Add(c.after).Sub(deployment.Clock.Now()))

			// When it is used.
			status, body := sendRequest(t, deployment.Member(t), currentRequest(t, api, http.MethodGet))

			// Then the last use is saved or not as c says, and nothing else.
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			want := before
			if c.saved {
				want.LastUsedAt = deployment.Clock.Now()
			}
			assert.Equal(t, want, newestSession(t, deployment, member))
		})
	}
}

// A cookie that names no session of an active account signs no one in.
func TestSessionCurrentRefused(t *testing.T) {
	t.Parallel()
	for name, secret := range map[string]string{
		"malformed": "malformed",
		// 32 bytes, as a real one is.
		"unknown": base64.RawURLEncoding.EncodeToString(make([]byte, 32)),
	} {
		t.Run("a secret that is "+name, func(t *testing.T) {
			t.Parallel()
			// Given a session cookie amplop never gave.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			request := currentRequest(t, api, http.MethodGet)
			request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: secret})

			// When it is sent.
			got := answerOf(t, servertest.NewClient(t), request)

			// Then no one is signed in.
			assertSessionRefused(t, got)
		})
	}

	// Deactivating through the API ends every session, so only a direct
	// write to the database leaves one.
	t.Run("a session whose member was deactivated in the database", func(t *testing.T) {
		t.Parallel()
		// Given a signed-in member whose account was deactivated there.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		member := memberID(t, deployment, servertest.MemberEmail)
		setDeactivated := func(at *time.Time) {
			_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE id = $2", at, member)
			require.NoError(t, err)
		}
		now := deployment.Clock.Now()
		setDeactivated(&now)
		// Long enough that a request would save the session's last use.
		deployment.Clock.Advance(session.TouchInterval)
		before := newestSession(t, deployment, member)

		// When their browser asks who is signed in.
		got := answerOf(t, deployment.Member(t), currentRequest(t, api, http.MethodGet))

		// Then no one is, and a refused request is no use of the session,
		// until the account is active again.
		assertSessionRefused(t, got)
		assert.Equal(t, before, newestSession(t, deployment, member))
		setDeactivated(nil)
		status, body := sendRequest(t, deployment.Member(t), currentRequest(t, api, http.MethodGet))
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
	})
}

// Signing out ends the browser's own session alone and clears its cookie.
func TestSessionSignOut(t *testing.T) {
	t.Parallel()

	t.Run("this session alone", func(t *testing.T) {
		t.Parallel()
		// Given a member signed in from two browsers.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		member := memberID(t, deployment, servertest.MemberEmail)
		signedOut, _ := signInAs(t, api, servertest.MemberEmail, "")
		other := deployment.Member(t)

		// When they sign out of one.
		got := answerOf(t, signedOut, currentRequest(t, api, http.MethodDelete))

		// Then that session is gone, and the other still works.
		require.Equal(t, http.StatusNoContent, got.status, "body: %s", got.body)
		assert.Empty(t, got.body)
		assertClearsCookie(t, got.header, sessionCookieName)
		assert.Equal(t, 1, rowsOf(t, deployment, "transient.sessions", member))
		status, body := sendRequest(t, other, currentRequest(t, api, http.MethodGet))
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
	})

	t.Run("an administrator who still needs two-factor", func(t *testing.T) {
		t.Parallel()
		// Given an administrator whose session can only set it up.
		deployment, api, admin := adminWithoutTOTP(t)

		// When they sign out.
		got := answerOf(t, admin, currentRequest(t, api, http.MethodDelete))

		// Then they are signed out.
		require.Equal(t, http.StatusNoContent, got.status, "body: %s", got.body)
		assert.Zero(t, countRows(t, deployment, "transient.sessions"))
	})

	t.Run("of two cookies, the one that was checked", func(t *testing.T) {
		t.Parallel()
		// Given a request that carries the cookies of two sessions, of which
		// the check reads the first.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		_, first := signInAs(t, api, servertest.MemberEmail, "")
		_, second := signInAs(t, api, servertest.MemberEmail, "")
		request := currentRequest(t, api, http.MethodDelete)
		for _, secret := range []string{first, second} {
			request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: secret})
		}

		// When it signs out.
		got := answerOf(t, servertest.NewClient(t), request)

		// Then the first session is ended, and the second is not.
		require.Equal(t, http.StatusNoContent, got.status, "body: %s", got.body)
		for secret, want := range map[string]int{first: http.StatusUnauthorized, second: http.StatusOK} {
			current := currentRequest(t, api, http.MethodGet)
			current.AddCookie(&http.Cookie{Name: sessionCookieName, Value: secret})
			status, body := sendRequest(t, servertest.NewClient(t), current)
			assert.Equal(t, want, status, "body: %s", body)
		}
	})

	t.Run("a database that refuses it", func(t *testing.T) {
		t.Parallel()
		// Given a signed-in member and a database that deletes no session.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		member := deployment.Member(t)
		_, err := deployment.DB.Exec(t.Context(), `
			CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;
			CREATE TRIGGER refuse_write BEFORE DELETE ON transient.sessions FOR EACH ROW EXECUTE FUNCTION refuse_write();`)
		require.NoError(t, err)

		// When they sign out.
		got := answerOf(t, member, servertest.ExpectStatus(currentRequest(t, api, http.MethodDelete), http.StatusInternalServerError))

		// Then the browser keeps the cookie, so signing out can be tried
		// again.
		require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
		assert.Empty(t, got.header.Values("Set-Cookie"))
		assert.NotContains(t, string(got.body), "write refused")
		status, body := sendRequest(t, member, currentRequest(t, api, http.MethodGet))
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
	})
}

// currentRequest returns a request of method to api's current session: GET
// reads it, and DELETE signs out.
func currentRequest(t *testing.T, api *servertest.Copy, method string) *http.Request {
	t.Helper()
	return jsonRequest(t, method, api.URL.JoinPath("/api/v0/sessions/current").String(), "")
}

// assertSessionRefused checks that got says no one is signed in, and leaves
// the browser's cookies alone: a sign-in answered meanwhile, e.g. in another
// tab, may have given it a new session.
func assertSessionRefused(t *testing.T, got awayAnswer) {
	t.Helper()
	require.Equal(t, http.StatusUnauthorized, got.status, "body: %s", got.body)
	typ, _ := problemOf(t, got.body)
	assert.Equal(t, unauthenticatedType, typ)
	assert.Empty(t, got.header.Values("Set-Cookie"))
}

// signInAs signs the account with email in through api from a new browser,
// which calls itself userAgent, and returns the browser's client and its
// session's secret. [passwordOf] must know the account, which must have no
// two-factor authentication.
func signInAs(t *testing.T, api *servertest.Copy, email, userAgent string) (*http.Client, string) {
	t.Helper()
	client := servertest.NewClient(t)
	request := signInRequest(t, api, email, passwordOf(email))
	request.Header.Set("User-Agent", userAgent)
	got := answerOf(t, client, request)
	require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
	require.JSONEq(t, signInCompleteBody, string(got.body))
	return client, setCookieOf(t, got.header, sessionCookieName).Value
}
