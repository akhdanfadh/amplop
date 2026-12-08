package identityapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/attemptlimit"
)

// Every throttle's 429 says how long to wait, in whole seconds.
func TestRetryAfter(t *testing.T) {
	// refused returns err as a throttle reports it: 90 seconds and a
	// millisecond to wait, which rounds up to 91.
	refused := func(err error) error {
		return &attemptlimit.Error{Err: err, Wait: 90*time.Second + time.Millisecond}
	}
	for _, c := range []struct {
		name string
		send func() *httptest.ResponseRecorder
		typ  string
	}{
		{"setup", func() *httptest.ResponseRecorder {
			api := newAPI(discard, Services{Setup: &fakeSetup{}, Throttle: &fakeThrottle{beginErr: refused(session.ErrThrottled)}})
			request := httptest.NewRequest(http.MethodPost, "/api/v0/setup", strings.NewReader(setupBody(t, setupFields())))
			request.Header.Set("Origin", "http://"+request.Host)
			request.Header.Set("Content-Type", jsonContentType)
			response := httptest.NewRecorder()
			api.Handler().ServeHTTP(response, request)
			return response
		}, "sign-in-throttled"},
		{"sign-in", func() *httptest.ResponseRecorder {
			return postSession(newAPI(discard, Services{Session: &fakeSessions{err: refused(session.ErrThrottled)}}), signInHTTPBody)
		}, "sign-in-throttled"},
		{"code sign-in", func() *httptest.ResponseRecorder {
			return postCode(newAPI(discard, Services{CodeSignIn: &fakeCodeSignIn{err: refused(totp.ErrThrottled)}}), `{"code":"012345"}`, "http://example.com")
		}, "totp-throttled"},
		{"TOTP setup code", func() *httptest.ResponseRecorder {
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), TOTP: &fakeTOTP{err: refused(totp.ErrThrottled)}})
			return postTOTP(api, "/enrollment/code", `{"code":"287082"}`, "http://example.com", totpAuthAuthenticated)
		}, "totp-throttled"},
		{"TOTP setup password", func() *httptest.ResponseRecorder {
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), TOTP: &fakeTOTP{err: refused(session.ErrThrottled)}})
			return postTOTP(api, "", `{"password":"pw"}`, "http://example.com", totpAuthAuthenticated)
		}, "sign-in-throttled"},
		{"backup codes", func() *httptest.ResponseRecorder {
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), Backups: &fakeBackups{err: refused(totp.ErrThrottled)}})
			return postTOTP(api, "/backup-codes", `{"code":"287082"}`, "http://example.com", totpAuthAuthenticated)
		}, "totp-throttled"},
		{"TOTP turn-off", func() *httptest.ResponseRecorder {
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), Disabler: &fakeDisabler{err: refused(totp.ErrThrottled)}})
			return postDisableTOTP(api, `{"code":"287082"}`, "http://example.com", totpAuthAuthenticated)
		}, "totp-throttled"},
		{"verification link", func() *httptest.ResponseRecorder {
			api := newAPI(discard, Services{EmailVerification: &fakeEmailVerification{err: refused(emailverification.ErrThrottled)}, Session: memberSessions(account.RoleMember)})
			return sendSessionRequest(api, http.MethodPost, "/account/email-verification")
		}, "email-verification-throttled"},
		{"password reset link", func() *httptest.ResponseRecorder {
			api := newAPI(discard, Services{PasswordResetRequests: &fakeResetRequests{err: refused(passwordreset.ErrThrottled)}})
			return postPublic(api, passwordResetLinksPath, `{"email":"member@example.org"}`)
		}, "password-reset-throttled"},
	} {
		t.Run(c.name, func(t *testing.T) {
			response := c.send()

			require.Equal(t, http.StatusTooManyRequests, response.Code, response.Body.String())
			assert.Equal(t, httpapi.ProblemPrefix+c.typ, decodeJSON(t, response.Body.Bytes())["type"])
			assert.Equal(t, "91", response.Header().Get(httpapi.RetryAfterHeader))
		})
	}
}
