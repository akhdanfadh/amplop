package identityapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// tenCodes is a backup-code set a fake returns.
var tenCodes = []string{
	"ABCDE-FGHJK", "MNPQR-STUVW", "XYZ23-45678", "9ABCD-EFGHJ", "KMNPQ-RSTUV",
	"WXYZ2-34567", "89ABC-DEFGH", "JKMNP-QRSTU", "VWXYZ-23456", "789AB-CDEFG",
}

// secretCodes returns codes as a service returns them.
func secretCodes(codes ...string) []sensitive.Text {
	secrets := make([]sensitive.Text, len(codes))
	for i, code := range codes {
		secrets[i] = sensitive.NewText(code)
	}
	return secrets
}

type fakeTOTP struct {
	status   totp.Status
	started  totp.Started
	codes    totp.Codes
	err      error
	calls    int
	user     account.User
	userID   int64
	password string
	code     string
	addr     netip.Addr
}

func (f *fakeTOTP) Status(_ context.Context, userID memberid.ID) (totp.Status, error) {
	f.calls++
	f.userID = userID.Int64()
	return f.status, f.err
}

func (f *fakeTOTP) Start(_ context.Context, user account.User, password sensitive.Text, addr netip.Addr) (totp.Started, error) {
	f.calls++
	f.user, f.password, f.addr = user, password.Reveal(), addr
	return f.started, f.err
}

func (f *fakeTOTP) VerifyCode(_ context.Context, userID memberid.ID, code sensitive.Text) (totp.Codes, error) {
	f.calls++
	f.userID, f.code = userID.Int64(), code.Reveal()
	return f.codes, f.err
}

func (f *fakeTOTP) ShowWaiting(_ context.Context, user account.User, password sensitive.Text, addr netip.Addr) (totp.Codes, error) {
	f.calls++
	f.user, f.password, f.addr = user, password.Reveal(), addr
	return f.codes, f.err
}

func (f *fakeTOTP) Cancel(_ context.Context, userID memberid.ID) error {
	f.calls++
	f.userID = userID.Int64()
	return f.err
}

type totpAuth int

const (
	totpAuthAnonymous totpAuth = iota
	totpAuthAuthenticated
)

func requestTOTP(api *httpapi.API, method string, auth totpAuth) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "/api/v0/totp", nil)
	request.Header.Set("Origin", "http://"+request.Host)
	if auth == totpAuthAuthenticated {
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionSecret})
	}
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	return response
}

// postTOTP sends body as JSON to the two-factor operation at path, below
// /api/v0/totp.
func postTOTP(api *httpapi.API, path, body, origin string, auth totpAuth) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/v0/totp"+path, strings.NewReader(body))
	request.Header.Set("Content-Type", jsonContentType)
	request.Header.Set("Origin", origin)
	request.Header.Set("User-Agent", "amplop-totp-test/1.0")
	if auth == totpAuthAuthenticated {
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionSecret})
	}
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	return response
}

// enrollingSessions is an administrator without two-factor, whose session
// has enrollment access.
func enrollingSessions() *session.Service {
	return memberSessions(account.RoleAdmin)
}

// confirmedSessions is an account with two-factor on.
func confirmedSessions(role account.Role) *session.Service {
	state := memberState(role)
	state.TOTPConfirmed = true
	return signedInAs(state)
}

// throttledFor returns err as a throttle reports it, with a wait.
func throttledFor(err error) error {
	return &attemptlimit.Error{Err: err, Wait: time.Minute}
}

// assertFieldHoldsDetail asserts that body's one input error is on field
// and reads as the problem's detail, so a form that shows only the field
// loses nothing.
func assertFieldHoldsDetail(t *testing.T, body []byte, field string) {
	t.Helper()
	problem := decodeJSON(t, body)
	errs, ok := problem["errors"].([]any)
	require.True(t, ok, "no input errors")
	require.Len(t, errs, 1)
	input, ok := errs[0].(map[string]any)
	require.True(t, ok, "input error is not an object")
	assert.Equal(t, field, input["location"])
	assert.Equal(t, problem["detail"], input["message"])
}

// assertCodeFieldHoldsDetail is [assertFieldHoldsDetail] for body.code.
func assertCodeFieldHoldsDetail(t *testing.T, body []byte) {
	t.Helper()
	assertFieldHoldsDetail(t, body, "body.code")
}

// ========================
// Status and start
// ========================

func TestStartTOTPEnrollment(t *testing.T) {
	for _, role := range []account.Role{account.RoleMember, account.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			sessions := memberSessions(role)
			service := &fakeTOTP{started: totp.Started{Secret: sensitive.NewText("manual-secret"), URI: sensitive.NewText("otpauth://test")}}
			var logs bytes.Buffer
			api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{TOTP: service, Session: sessions})

			response := postTOTP(api, "", `{"password":"current password"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, http.StatusCreated, response.Code, response.Body.String())
			assert.JSONEq(t, `{"data":{"secret":"manual-secret","uri":"otpauth://test"}}`, response.Body.String())
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assert.Equal(t, memberState(role).User, service.user)
			assert.Equal(t, "current password", service.password)
			assert.Equal(t, netip.MustParseAddr("192.0.2.1"), service.addr, "wrong passwords count per client")
			assert.Equal(t, 1, service.calls)
			for _, secret := range []string{"current password", service.started.Secret.Reveal(), service.started.URI.Reveal()} {
				assert.NotContains(t, logs.String(), secret)
			}
		})
	}
}

func TestGetTOTPStatus(t *testing.T) {
	for _, status := range []totp.Status{
		{State: totp.StateOff},
		{State: totp.StatePending},
		{State: totp.StatePending, BackupCodesWaiting: true},
		{State: totp.StateExpired},
		{State: totp.StateOn, BackupCodesLeft: 7},
		{State: totp.StateOn, BackupCodesLeft: 10, BackupCodesWaiting: true},
	} {
		t.Run(fmt.Sprintf("%s %t", status.State, status.BackupCodesWaiting), func(t *testing.T) {
			service := &fakeTOTP{status: status}
			response := requestTOTP(newAPI(discard, Services{TOTP: service, Session: enrollingSessions()}), http.MethodGet, totpAuthAuthenticated)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.JSONEq(t, fmt.Sprintf(`{"data":{"status":"%s","backupCodesLeft":%d,"backupCodesWaiting":%t}}`,
				status.State, status.BackupCodesLeft, status.BackupCodesWaiting), response.Body.String())
			assert.Equal(t, int64(42), service.userID)
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
		})
	}
}

func TestTOTPRequiresSession(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			service := &fakeTOTP{}
			response := requestTOTP(newAPI(discard, Services{TOTP: service}), method, totpAuthAnonymous)
			require.Equal(t, http.StatusUnauthorized, response.Code)
			assert.Zero(t, service.calls)
			assert.NotContains(t, response.Body.String(), "secret")
		})
	}
}

func TestStartTOTPProblems(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"already on", totp.ErrAlreadyOn, http.StatusConflict, "totp-already-on"},
		{"code checked", totp.ErrCodeChecked, http.StatusConflict, "totp-code-checked"},
		{"wrong password", account.ErrInvalidCredentials, http.StatusUnprocessableEntity, "invalid-password"},
		{"throttled", throttledFor(session.ErrThrottled), http.StatusTooManyRequests, "sign-in-throttled"},
		// An account removed or deactivated after its session was checked
		// is answered as signed out.
		{"account removed", account.ErrUserNotFound, http.StatusUnauthorized, "unauthenticated"},
		{"account deactivated", account.ErrDeactivated, http.StatusUnauthorized, "unauthenticated"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeTOTP{err: fmt.Errorf("wrapped: %w", c.err), started: totp.Started{Secret: sensitive.NewText("must-not-reveal")}}
			api := newAPI(discard, Services{TOTP: service, Session: memberSessions(account.RoleMember)})

			response := postTOTP(api, "", `{"password":"wrong password"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
			assertSessionCookieCleared(t, response, c.problem == "unauthenticated")
			assert.NotContains(t, response.Body.String(), "must-not-reveal")
			assert.NotContains(t, response.Body.String(), "wrong password")
			if c.problem == "invalid-password" {
				assertFieldHoldsDetail(t, response.Body.Bytes(), "body.password")
			}
			if c.problem == "sign-in-throttled" {
				assert.NotEmpty(t, response.Header().Get(httpapi.RetryAfterHeader))
			}
		})
	}
}

func TestStartTOTPRequestGate(t *testing.T) {
	for _, c := range []struct {
		name, body, origin string
		auth               totpAuth
		status             int
	}{
		{"anonymous before parsing", `{`, "http://example.com", totpAuthAnonymous, http.StatusUnauthorized},
		{"cross origin", `{"password":"pw"}`, "https://untrusted.example", totpAuthAuthenticated, http.StatusForbidden},
		{"missing password", `{}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"too long", `{"password":"` + strings.Repeat("p", 129) + `"}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeTOTP{}
			api := newAPI(discard, Services{TOTP: service, Session: memberSessions(account.RoleMember)})

			response := postTOTP(api, "", c.body, c.origin, c.auth)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Zero(t, service.calls)
		})
	}
}

func TestTOTPUnexpectedFailure(t *testing.T) {
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		t.Run(method, func(t *testing.T) {
			service := &fakeTOTP{err: errors.New("private storage cause")}
			var logs bytes.Buffer
			api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{TOTP: service, Session: memberSessions(account.RoleMember)})
			var response *httptest.ResponseRecorder
			if method == http.MethodGet {
				response = requestTOTP(api, method, totpAuthAuthenticated)
			} else {
				response = postTOTP(api, "", `{"password":"pw"}`, "http://example.com", totpAuthAuthenticated)
			}
			require.Equal(t, http.StatusInternalServerError, response.Code)
			assert.NotContains(t, response.Body.String(), "private storage cause")
			assert.Contains(t, logs.String(), "private storage cause")
		})
	}
}

// ========================
// Enrollment code check
// ========================

func TestCheckTOTPEnrollmentCode(t *testing.T) {
	service := &fakeTOTP{codes: totp.Codes{Codes: secretCodes(tenCodes...), Token: sensitive.NewText("one-time-token")}}
	var logs bytes.Buffer
	api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{TOTP: service, Session: enrollingSessions()})

	response := postTOTP(api, "/enrollment/code", `{"code":"012345"}`, "http://example.com", totpAuthAuthenticated)

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Data waitingBackupCodes `json:"data"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, tenCodes, body.Data.BackupCodes)
	assert.Equal(t, "one-time-token", body.Data.Token)
	assert.Equal(t, int64(42), service.userID)
	assert.Equal(t, "012345", service.code)
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	assert.Empty(t, response.Result().Cookies(), "two-factor is still off; the session stays")
	for _, secret := range append([]string{"012345", "one-time-token", sessionSecret}, tenCodes...) {
		assert.NotContains(t, logs.String(), secret)
	}
}

func TestCheckTOTPCodeProblems(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"invalid code", totp.ErrInvalidCode, http.StatusUnprocessableEntity, "invalid-totp-code"},
		{"not pending", totp.ErrNotPending, http.StatusConflict, "totp-not-pending"},
		{"expired", totp.ErrEnrollmentExpired, http.StatusConflict, "totp-enrollment-expired"},
		{"code checked", totp.ErrCodeChecked, http.StatusConflict, "totp-code-checked"},
		{"already on", totp.ErrAlreadyOn, http.StatusConflict, "totp-already-on"},
		{"throttled", totp.ErrThrottled, http.StatusTooManyRequests, "totp-throttled"},
		{"account removed", account.ErrUserNotFound, http.StatusUnauthorized, "unauthenticated"},
		{"commit failed", errors.New("private commit failure"), http.StatusInternalServerError, "internal-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeTOTP{err: fmt.Errorf("check: %w", c.err), codes: totp.Codes{Codes: secretCodes("must-not-reveal")}}
			api := newAPI(discard, Services{TOTP: service, Session: enrollingSessions()})

			response := postTOTP(api, "/enrollment/code", `{"code":"012345"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
			assertSessionCookieCleared(t, response, c.problem == "unauthenticated")
			for _, secret := range []string{"012345", "must-not-reveal", "private commit failure"} {
				assert.NotContains(t, response.Body.String(), secret)
			}
			if c.problem == "invalid-totp-code" {
				assertCodeFieldHoldsDetail(t, response.Body.Bytes())
			}
		})
	}
}

func TestCheckTOTPCodeRequestGate(t *testing.T) {
	for _, c := range []struct {
		name, body, origin string
		auth               totpAuth
		status             int
	}{
		{"anonymous before parsing", `{`, "http://example.com", totpAuthAnonymous, http.StatusUnauthorized},
		{"cross origin", `{"code":"287082"}`, "https://untrusted.example", totpAuthAuthenticated, http.StatusForbidden},
		{"missing body", ``, "http://example.com", totpAuthAuthenticated, http.StatusBadRequest},
		{"missing code", `{}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"wrong type", `{"code":287082}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"too long", `{"code":"1234567"}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeTOTP{}
			api := newAPI(discard, Services{TOTP: service, Session: enrollingSessions()})

			response := postTOTP(api, "/enrollment/code", c.body, c.origin, c.auth)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Zero(t, service.calls)
			assert.NotContains(t, response.Body.String(), "287082")
		})
	}
}

// ========================
// Enrollment finish
// ========================

type fakeEnrollment struct {
	issued  session.Finished
	err     error
	current session.Authenticated
	token   string
	device  session.Device
	calls   int
}

func (f *fakeEnrollment) FinishEnrollment(_ context.Context, current session.Authenticated, token sensitive.Text, device session.Device) (session.Finished, error) {
	f.calls++
	f.current, f.token, f.device = current, token.Reveal(), device
	return f.issued, f.err
}

func TestFinishTOTPEnrollment(t *testing.T) {
	sessions := enrollingSessions()
	expires := cookieTime.Add(2 * time.Hour)
	service := &fakeEnrollment{issued: session.Finished{
		Secret:          sensitive.NewText("replacement-cookie-secret"),
		ExpiresAt:       expires,
		BackupCodesLeft: 10,
	}}
	var logs bytes.Buffer
	api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{Session: sessions, Enrollment: service, Now: cookieClock})

	response := postTOTP(api, "/enrollment/finish", `{"token":"one-time-token"}`, "http://example.com", totpAuthAuthenticated)

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.JSONEq(t, `{"data":{"status":"on","backupCodesLeft":10,"backupCodesWaiting":false}}`, response.Body.String())
	identity := session.Identity{User: memberState(account.RoleAdmin).User, Access: access.Enrollment, TOTPRequired: true}
	assert.Equal(t, identity, service.current.Identity)
	assert.NotZero(t, service.current.Session)
	assert.Equal(t, "one-time-token", service.token)
	assert.Equal(t, session.Device{UserAgent: "amplop-totp-test/1.0", Addr: netip.MustParseAddr("192.0.2.1")}, service.device)
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	cookies := response.Result().Cookies()
	require.Len(t, cookies, 1)
	cookie := cookies[0]
	assert.Equal(t, sessionCookieName, cookie.Name)
	assert.Equal(t, service.issued.Secret.Reveal(), cookie.Value)
	assert.Equal(t, "/", cookie.Path)
	assert.Empty(t, cookie.Domain)
	assert.True(t, cookie.Secure)
	assert.True(t, cookie.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
	assert.Equal(t, int((2*time.Hour)/time.Second), cookie.MaxAge)
	for _, secret := range []string{"one-time-token", sessionSecret, service.issued.Secret.Reveal()} {
		assert.NotContains(t, logs.String(), secret)
	}
	assert.NotContains(t, response.Body.String(), service.issued.Secret.Reveal())
}

func TestFinishTOTPProblems(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"not pending", totp.ErrNotPending, http.StatusConflict, "totp-not-pending"},
		{"expired", totp.ErrEnrollmentExpired, http.StatusConflict, "totp-enrollment-expired"},
		{"not waiting", totp.ErrNotWaiting, http.StatusConflict, "backup-codes-not-waiting"},
		{"already on", totp.ErrAlreadyOn, http.StatusConflict, "totp-already-on"},
		{"session revoked while finishing", session.ErrUnauthenticated, http.StatusUnauthorized, "unauthenticated"},
		{"commit failed", errors.New("private commit failure"), http.StatusInternalServerError, "internal-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeEnrollment{err: fmt.Errorf("finish: %w", c.err), issued: session.Finished{Secret: sensitive.NewText("must-not-issue")}}
			api := newAPI(discard, Services{Session: enrollingSessions(), Enrollment: service})

			response := postTOTP(api, "/enrollment/finish", `{"token":"one-time-token"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
			assertSessionCookieCleared(t, response, c.problem == "unauthenticated")
			for _, secret := range []string{"one-time-token", "must-not-issue", "private commit failure"} {
				assert.NotContains(t, response.Body.String(), secret)
			}
		})
	}
}

func TestFinishTOTPRequestGate(t *testing.T) {
	for _, c := range []struct {
		name, body, origin string
		auth               totpAuth
		status             int
	}{
		{"anonymous before parsing", `{`, "http://example.com", totpAuthAnonymous, http.StatusUnauthorized},
		{"cross origin", `{"token":"t"}`, "https://untrusted.example", totpAuthAuthenticated, http.StatusForbidden},
		{"missing token", `{}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"too long", `{"token":"` + strings.Repeat("t", 65) + `"}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeEnrollment{}
			api := newAPI(discard, Services{Session: enrollingSessions(), Enrollment: service})

			response := postTOTP(api, "/enrollment/finish", c.body, c.origin, c.auth)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Zero(t, service.calls)
		})
	}
}

// ========================
// Waiting backup codes
// ========================

func TestShowWaitingBackupCodes(t *testing.T) {
	service := &fakeTOTP{codes: totp.Codes{Codes: secretCodes(tenCodes...), Token: sensitive.NewText("fresh-token")}}
	var logs bytes.Buffer
	api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{TOTP: service, Session: enrollingSessions()})

	response := postTOTP(api, "/backup-codes/waiting", `{"password":"current password"}`, "http://example.com", totpAuthAuthenticated)

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	var body struct {
		Data waitingBackupCodes `json:"data"`
	}
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
	assert.Equal(t, tenCodes, body.Data.BackupCodes)
	assert.Equal(t, "fresh-token", body.Data.Token)
	assert.Equal(t, "current password", service.password)
	assert.Equal(t, netip.MustParseAddr("192.0.2.1"), service.addr)
	assert.Empty(t, response.Result().Cookies())
	for _, secret := range append([]string{"current password", "fresh-token"}, tenCodes...) {
		assert.NotContains(t, logs.String(), secret)
	}
}

func TestShowWaitingBackupCodesProblems(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"not waiting", totp.ErrNotWaiting, http.StatusConflict, "backup-codes-not-waiting"},
		{"expired", totp.ErrEnrollmentExpired, http.StatusConflict, "totp-enrollment-expired"},
		{"two-factor on", totp.ErrAlreadyOn, http.StatusConflict, "totp-already-on"},
		{"wrong password", account.ErrInvalidCredentials, http.StatusUnprocessableEntity, "invalid-password"},
		{"throttled", throttledFor(session.ErrThrottled), http.StatusTooManyRequests, "sign-in-throttled"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeTOTP{err: c.err, codes: totp.Codes{Codes: secretCodes("must-not-reveal")}}
			api := newAPI(discard, Services{TOTP: service, Session: enrollingSessions()})

			response := postTOTP(api, "/backup-codes/waiting", `{"password":"pw"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
			assert.NotContains(t, response.Body.String(), "must-not-reveal")
		})
	}
}

// ========================
// Backup-code replacement
// ========================

type fakeBackups struct {
	codes  totp.Codes
	active int
	err    error
	calls  int
	userID int64
	code   string
	token  string
}

func (f *fakeBackups) Replace(_ context.Context, userID memberid.ID, code sensitive.Text) (totp.Codes, error) {
	f.calls++
	f.userID, f.code = userID.Int64(), code.Reveal()
	return f.codes, f.err
}

func (f *fakeBackups) Finish(_ context.Context, userID memberid.ID, token sensitive.Text) (int, error) {
	f.calls++
	f.userID, f.token = userID.Int64(), token.Reveal()
	return f.active, f.err
}

func TestReplaceBackupCodes(t *testing.T) {
	for _, role := range []account.Role{account.RoleMember, account.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			service := &fakeBackups{codes: totp.Codes{Codes: secretCodes(tenCodes...), Token: sensitive.NewText("one-time-token")}}
			var logs bytes.Buffer
			api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{Session: confirmedSessions(role), Backups: service})

			response := postTOTP(api, "/backup-codes", `{"code":"012345"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			var body struct {
				Data waitingBackupCodes `json:"data"`
			}
			require.NoError(t, json.Unmarshal(response.Body.Bytes(), &body))
			assert.Equal(t, tenCodes, body.Data.BackupCodes)
			assert.Equal(t, "one-time-token", body.Data.Token)
			assert.Equal(t, int64(42), service.userID)
			assert.Equal(t, "012345", service.code)
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assert.Empty(t, response.Result().Cookies(), "replacement does not replace or clear sessions")
			for _, secret := range append([]string{"012345", "one-time-token", sessionSecret}, tenCodes...) {
				assert.NotContains(t, logs.String(), secret)
			}
		})
	}
}

func TestReplaceBackupCodesProblems(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"not on", totp.ErrNotOn, http.StatusConflict, "totp-not-on"},
		{"invalid code", totp.ErrInvalidCode, http.StatusUnprocessableEntity, "invalid-totp-code"},
		{"throttled", totp.ErrThrottled, http.StatusTooManyRequests, "totp-throttled"},
		{"deleted user", account.ErrUserNotFound, http.StatusUnauthorized, "unauthenticated"},
		{"commit failure", errors.New("private storage cause"), http.StatusInternalServerError, "internal-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeBackups{codes: totp.Codes{Codes: secretCodes("must-not-reveal")}, err: fmt.Errorf("replace: %w", c.err)}
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), Backups: service})

			response := postTOTP(api, "/backup-codes", `{"code":"012345"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
			assertSessionCookieCleared(t, response, c.problem == "unauthenticated")
			for _, secret := range []string{"012345", "must-not-reveal", "private storage cause"} {
				assert.NotContains(t, response.Body.String(), secret)
			}
			if c.err == totp.ErrInvalidCode {
				assertCodeFieldHoldsDetail(t, response.Body.Bytes())
			}
		})
	}
}

func TestReplaceBackupCodesRequestGate(t *testing.T) {
	for _, c := range []struct {
		name, body, origin string
		auth               totpAuth
		status             int
	}{
		{"anonymous before parsing", `{`, "http://example.com", totpAuthAnonymous, http.StatusUnauthorized},
		{"cross origin", `{"code":"012345"}`, "https://untrusted.example", totpAuthAuthenticated, http.StatusForbidden},
		{"missing code", `{}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"wrong type", `{"code":123456}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"backup code", `{"code":"ABCDE-FGHJK"}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeBackups{}
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), Backups: service})

			response := postTOTP(api, "/backup-codes", c.body, c.origin, c.auth)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Zero(t, service.calls)
		})
	}
}

func TestFinishBackupReplacement(t *testing.T) {
	service := &fakeBackups{active: 10}
	api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), Backups: service})

	response := postTOTP(api, "/backup-codes/finish", `{"token":"one-time-token"}`, "http://example.com", totpAuthAuthenticated)

	require.Equal(t, http.StatusOK, response.Code, response.Body.String())
	assert.JSONEq(t, `{"data":{"status":"on","backupCodesLeft":10,"backupCodesWaiting":false}}`, response.Body.String())
	assert.Equal(t, int64(42), service.userID)
	assert.Equal(t, "one-time-token", service.token)
	assert.Empty(t, response.Result().Cookies())
}

func TestFinishBackupReplacementProblems(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"not waiting", totp.ErrNotWaiting, http.StatusConflict, "backup-codes-not-waiting"},
		{"not on", totp.ErrNotOn, http.StatusConflict, "totp-not-on"},
		{"deleted user", account.ErrUserNotFound, http.StatusUnauthorized, "unauthenticated"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeBackups{err: c.err}
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), Backups: service})

			response := postTOTP(api, "/backup-codes/finish", `{"token":"one-time-token"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
		})
	}
}

// ========================
// Enrollment access
// ========================

// An administrator without two-factor may call the enrollment operations and
// nothing else that needs a session.
func TestEnrollmentAccess(t *testing.T) {
	services := Services{
		Session: enrollingSessions(), TOTP: &fakeTOTP{}, Enrollment: &fakeEnrollment{},
		Backups: &fakeBackups{}, Disabler: &fakeDisabler{},
	}
	api := newAPI(discard, services)
	allowed := []struct{ method, path, body string }{
		{http.MethodGet, "/sessions/current", ""},
		{http.MethodDelete, "/sessions/current", ""},
		{http.MethodGet, "/totp", ""},
		{http.MethodPost, "/totp", `{"password":"pw"}`},
		{http.MethodPost, "/totp/enrollment/code", `{"code":"012345"}`},
		{http.MethodPost, "/totp/enrollment/finish", `{"token":"t"}`},
		{http.MethodPost, "/totp/backup-codes/waiting", `{"password":"pw"}`},
		{http.MethodDelete, "/totp/enrollment", ""},
	}
	for _, c := range allowed {
		response := requestAuthenticated(api, c.method, c.path, c.body)
		assert.NotEqual(t, http.StatusForbidden, response.Code, "%s %s: %s", c.method, c.path, response.Body.String())
	}
	refused := []struct{ method, path, body string }{
		{http.MethodPost, "/totp/backup-codes", `{"code":"012345"}`},
		{http.MethodPost, "/totp/backup-codes/finish", `{"token":"t"}`},
		{http.MethodPost, "/totp/disable", `{"code":"012345"}`},
		{http.MethodGet, "/sessions", ""},
		{http.MethodDelete, "/sessions/others", ""},
		{http.MethodPost, "/account/email-verification", ""},
		{http.MethodGet, "/members", ""},
	}
	for _, c := range refused {
		response := requestAuthenticated(api, c.method, c.path, c.body)
		require.Equal(t, http.StatusForbidden, response.Code, "%s %s: %s", c.method, c.path, response.Body.String())
		assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/totp-required"`, "%s %s", c.method, c.path)
	}
}

func TestTOTPOpenAPI(t *testing.T) {
	doc := document(t, newAPI(discard, Services{}))
	for _, c := range []struct {
		method, path, id string
		access           access.Level
		statuses         []int
		setsCookie       bool
	}{
		{http.MethodGet, "/totp", "getTOTPStatus", access.Enrollment, []int{200, 401}, false},
		{http.MethodPost, "/totp", "startTOTPEnrollment", access.Enrollment, []int{201, 401, 409, 422, 429}, false},
		{http.MethodPost, "/totp/enrollment/code", "checkTOTPEnrollmentCode", access.Enrollment, []int{200, 401, 409, 422, 429}, false},
		{http.MethodPost, "/totp/enrollment/finish", "finishTOTPEnrollment", access.Enrollment, []int{200, 401, 409}, true},
		{http.MethodPost, "/totp/backup-codes/waiting", "showWaitingTOTPBackupCodes", access.Enrollment, []int{200, 401, 409, 422, 429}, false},
		{http.MethodDelete, "/totp/enrollment", "cancelTOTPEnrollment", access.Enrollment, []int{200, 401, 409}, false},
		{http.MethodPost, "/totp/backup-codes", "replaceTOTPBackupCodes", access.Member, []int{200, 401, 409, 422, 429}, false},
		{http.MethodPost, "/totp/backup-codes/finish", "finishTOTPBackupCodeReplacement", access.Member, []int{200, 401, 409}, false},
		{http.MethodPost, "/totp/disable", "disableTOTP", access.Member, []int{200, 401, 403, 409, 422, 429}, false},
	} {
		t.Run(c.id, func(t *testing.T) {
			path := doc.Paths[c.path]
			require.NotNil(t, path)
			op := map[string]*huma.Operation{http.MethodGet: path.Get, http.MethodPost: path.Post, http.MethodDelete: path.Delete}[c.method]
			require.NotNil(t, op)
			assert.Equal(t, c.id, op.OperationID)
			assert.Equal(t, c.access, levelOf(doc, op))
			assert.Equal(t, []map[string][]string{{httpapi.SessionScheme: {}}}, op.Security)
			for _, status := range c.statuses {
				require.NotNil(t, op.Responses[strconv.Itoa(status)], "status %d", status)
			}
			success := op.Responses[strconv.Itoa(c.statuses[0])]
			assert.Equal(t, c.setsCookie, success.Headers["Set-Cookie"] != nil)
		})
	}

	schemas := doc.Components.Schemas.Map()
	for name, field := range map[string]string{
		"PasswordProof": "password", "TotpEnrollmentCode": "code", "BackupCodesToken": "token",
		"TotpReplacementCode": "code", "TotpDisableCode": "code",
	} {
		input := schemas[name]
		require.NotNil(t, input, name)
		require.NotNil(t, input.Properties[field], name)
		assert.True(t, input.Properties[field].WriteOnly, name)
	}
	codes := schemas["WaitingBackupCodes"].Properties["backupCodes"]
	require.NotNil(t, codes)
	assert.False(t, codes.Nullable)
	require.NotNil(t, codes.MinItems)
	require.NotNil(t, codes.MaxItems)
	assert.Equal(t, 10, *codes.MinItems)
	assert.Equal(t, 10, *codes.MaxItems)
}

// ========================
// TOTP turn-off
// ========================

type fakeDisabler struct {
	err    error
	calls  int
	userID int64
	code   string
}

func (f *fakeDisabler) Disable(_ context.Context, userID memberid.ID, code sensitive.Text) error {
	f.calls++
	f.userID, f.code = userID.Int64(), code.Reveal()
	return f.err
}

func postDisableTOTP(api *httpapi.API, body, origin string, auth totpAuth) *httptest.ResponseRecorder {
	return postTOTP(api, "/disable", body, origin, auth)
}

func TestDisableTOTP(t *testing.T) {
	for _, code := range []string{"012345", "abcde-fghjk"} {
		t.Run(code, func(t *testing.T) {
			service := &fakeDisabler{}
			var logs bytes.Buffer
			api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{Session: memberSessions(account.RoleMember), Disabler: service})

			response := postDisableTOTP(api, `{"code":"`+code+`"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.JSONEq(t, `{"data":{"status":"off","backupCodesLeft":0,"backupCodesWaiting":false}}`, response.Body.String())
			assert.Equal(t, int64(42), service.userID)
			assert.Equal(t, code, service.code)
			assert.Equal(t, 1, service.calls)
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assert.Empty(t, response.Result().Cookies())
			assert.NotContains(t, response.Body.String(), code)
			assert.NotContains(t, logs.String(), code)
			assert.NotContains(t, logs.String(), sessionSecret)
		})
	}
}

func TestDisableTOTPProblems(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"admin", totp.ErrDisableForbidden, http.StatusForbidden, "totp-disable-forbidden"},
		{"not on", totp.ErrNotOn, http.StatusConflict, "totp-not-on"},
		{"invalid proof", totp.ErrInvalidCode, http.StatusUnprocessableEntity, "invalid-totp-proof"},
		{"throttled", totp.ErrThrottled, http.StatusTooManyRequests, "totp-throttled"},
		{"deleted user", account.ErrUserNotFound, http.StatusUnauthorized, "unauthenticated"},
		{"commit failure", errors.New("private turn-off cause"), http.StatusInternalServerError, "internal-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeDisabler{err: fmt.Errorf("turn off: %w", c.err)}
			sessions := memberSessions(account.RoleMember)
			if c.err == totp.ErrDisableForbidden {
				sessions = confirmedSessions(account.RoleAdmin)
			}
			api := newAPI(discard, Services{Session: sessions, Disabler: service})

			response := postDisableTOTP(api, `{"code":"012345"}`, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
			assert.Equal(t, 1, service.calls, "the service owns the locked role check")
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assertSessionCookieCleared(t, response, c.problem == "unauthenticated")
			assert.NotContains(t, response.Body.String(), "private turn-off cause")
			assert.NotContains(t, response.Body.String(), "012345")
			assert.NotContains(t, response.Body.String(), `"status":"off"`)
			if c.err == totp.ErrInvalidCode {
				assertCodeFieldHoldsDetail(t, response.Body.Bytes())
			}
		})
	}
}

func TestDisableTOTPRequestGate(t *testing.T) {
	for _, c := range []struct {
		name, body, origin string
		auth               totpAuth
		status             int
	}{
		{"anonymous before parsing", `{`, "http://example.com", totpAuthAnonymous, http.StatusUnauthorized},
		{"cross origin", `{"code":"012345"}`, "https://untrusted.example", totpAuthAuthenticated, http.StatusForbidden},
		{"missing code", `{}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"wrong type", `{"code":123456}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
		{"oversized", `{"code":"` + strings.Repeat("A", 129) + `"}`, "http://example.com", totpAuthAuthenticated, http.StatusUnprocessableEntity},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeDisabler{}
			api := newAPI(discard, Services{Session: memberSessions(account.RoleMember), Disabler: service})

			response := postDisableTOTP(api, c.body, c.origin, c.auth)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Zero(t, service.calls)
		})
	}
}

// ========================
// Enrollment cancellation
// ========================

func deleteTOTPEnrollment(api *httpapi.API, origin string, auth totpAuth) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodDelete, "/api/v0/totp/enrollment", nil)
	request.Header.Set("Origin", origin)
	if auth == totpAuthAuthenticated {
		request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionSecret})
	}
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	return response
}

func TestCancelTOTPEnrollment(t *testing.T) {
	for _, role := range []account.Role{account.RoleMember, account.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			sessions := memberSessions(role)
			service := &fakeTOTP{}
			var logs bytes.Buffer
			api := newAPI(slog.New(slog.NewTextHandler(&logs, nil)), Services{TOTP: service, Session: sessions})

			response := deleteTOTPEnrollment(api, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.JSONEq(t, `{"data":{"status":"off","backupCodesLeft":0,"backupCodesWaiting":false}}`, response.Body.String())
			assert.Equal(t, int64(42), service.userID, "use the checked account")
			assert.Equal(t, 1, service.calls, "success must not perform another status read")
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assert.Empty(t, response.Result().Cookies())
			assert.NotContains(t, logs.String(), sessionSecret)
		})
	}
}

func TestCancelTOTPFailures(t *testing.T) {
	for _, c := range []struct {
		name    string
		err     error
		status  int
		problem string
	}{
		{"confirmed", totp.ErrAlreadyOn, http.StatusConflict, "totp-already-on"},
		{"wrapped confirmed", fmt.Errorf("wrapped: %w", totp.ErrAlreadyOn), http.StatusConflict, "totp-already-on"},
		{"removed account", account.ErrUserNotFound, http.StatusUnauthorized, "unauthenticated"},
		{"wrapped removed account", fmt.Errorf("wrapped: %w", account.ErrUserNotFound), http.StatusUnauthorized, "unauthenticated"},
		{"storage failure", errors.New("private cancellation cause"), http.StatusInternalServerError, "internal-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeTOTP{err: c.err}
			api := newAPI(discard, Services{TOTP: service, Session: memberSessions(account.RoleMember)})

			response := deleteTOTPEnrollment(api, "http://example.com", totpAuthAuthenticated)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/`+c.problem+`"`)
			assert.Equal(t, 1, service.calls)
			assert.NotContains(t, response.Body.String(), "private cancellation cause")
			assert.NotContains(t, response.Body.String(), `"status":"off"`)
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assertSessionCookieCleared(t, response, c.problem == "unauthenticated")
		})
	}
}

func TestCancelTOTPRequestGate(t *testing.T) {
	for _, c := range []struct {
		name, origin string
		auth         totpAuth
		status       int
	}{
		{"anonymous", "http://example.com", totpAuthAnonymous, http.StatusUnauthorized},
		{"cross origin", "https://untrusted.example", totpAuthAuthenticated, http.StatusForbidden},
		{"missing source", "", totpAuthAuthenticated, http.StatusForbidden},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeTOTP{}
			api := newAPI(discard, Services{TOTP: service, Session: memberSessions(account.RoleMember)})

			response := deleteTOTPEnrollment(api, c.origin, c.auth)

			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Zero(t, service.calls)
		})
	}
}
