package httpapi

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
)

func TestAccessGate(t *testing.T) {
	member := session.Identity{User: account.User{ID: 42, Role: account.RoleMember}, Access: access.Member}
	adminPending := session.Identity{User: account.User{ID: 42, Role: account.RoleAdmin}, Access: access.Enrollment, TOTPRequired: true}
	admin := session.Identity{User: account.User{ID: 42, Role: account.RoleAdmin}, Access: access.Admin}
	for _, c := range []struct {
		name     string
		level    access.Level
		identity session.Identity
		cookie   string
		err      error
		code     int
		typ      string
	}{
		{"public", access.Public, member, "", nil, http.StatusOK, ""},
		{"no cookie", access.Member, member, "", nil, http.StatusUnauthorized, "unauthenticated"},
		{"expired", access.Member, member, "expired-secret", session.ErrUnauthenticated, http.StatusUnauthorized, "unauthenticated"},
		{"member", access.Member, member, "test-secret", nil, http.StatusOK, ""},
		{"pending admin", access.Enrollment, adminPending, "test-secret", nil, http.StatusOK, ""},
		{"member at enrollment level", access.Enrollment, member, "test-secret", nil, http.StatusOK, ""},
		{"pending admin as member", access.Member, adminPending, "test-secret", nil, http.StatusForbidden, "totp-required"},
		{"member as admin", access.Admin, member, "test-secret", nil, http.StatusForbidden, "forbidden"},
		{"pending admin as admin", access.Admin, adminPending, "test-secret", nil, http.StatusForbidden, "totp-required"},
		{"member cannot claim enrollment", access.Member, session.Identity{User: member.User, Access: access.Enrollment}, "test-secret", nil, http.StatusForbidden, "forbidden"},
		{"admin", access.Admin, admin, "test-secret", nil, http.StatusOK, ""},
		{"member cannot gain admin", access.Admin, session.Identity{User: member.User, Access: access.Admin}, "test-secret", nil, http.StatusForbidden, "forbidden"},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := &fakeSessions{identity: c.identity, currentErr: c.err}
			api := New(discard, Services{Session: service})
			called := false
			huma.Register(api.groups[c.level], huma.Operation{OperationID: "testAccess", Method: http.MethodGet, Path: "/test-access"}, func(ctx context.Context, _ *struct{}) (*output[healthStatus], error) {
				called = true
				if c.level != access.Public {
					assert.Equal(t, c.identity, currentFrom(ctx).Identity)
					assert.Equal(t, Caller{MemberID: memberid.From(42)}, CallerFrom(ctx))
				}
				return respondData(healthStatus{Status: "ok"}), nil
			})
			request := httptest.NewRequest(http.MethodGet, "/api/v0/test-access", nil)
			if c.cookie != "" {
				request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: c.cookie})
			}
			response := httptest.NewRecorder()

			api.Handler().ServeHTTP(response, request)

			require.Equal(t, c.code, response.Code, response.Body.String())
			assert.Equal(t, c.code == http.StatusOK, called)
			if c.typ != "" {
				assert.Equal(t, problemPrefix+c.typ, decodeJSON(t, response.Body.Bytes())["type"])
				assert.Equal(t, problemContentType, response.Header().Get("Content-Type"))
			}
			if c.code == http.StatusUnauthorized {
				cookies := response.Result().Cookies()
				require.Len(t, cookies, 1)
				assert.Equal(t, sessionCookieName, cookies[0].Name)
				assert.Negative(t, cookies[0].MaxAge)
				assert.Equal(t, "/", cookies[0].Path)
				assert.True(t, cookies[0].Secure)
				assert.True(t, cookies[0].HttpOnly)
			} else {
				assert.Empty(t, response.Result().Cookies())
			}
			if c.level == access.Public || c.cookie == "" {
				assert.Zero(t, service.currentCalls)
			} else {
				assert.Equal(t, 1, service.currentCalls)
			}
		})
	}
}

// An operation outside every group would run without the access check, so
// the closing pass refuses it. Registration ends at the first Handler call.
func TestAccessNoLevel(t *testing.T) {
	ok := func(context.Context, *struct{}) (*output[healthStatus], error) {
		return respondData(healthStatus{Status: "ok"}), nil
	}

	t.Run("outside every group", func(t *testing.T) {
		api := New(discard, Services{})
		huma.Register(api.api, huma.Operation{OperationID: "testUngrouped", Method: http.MethodGet, Path: "/test-ungrouped"}, ok)
		const refusal = "httpapi: no access level, registered outside every group: testUngrouped"
		assert.PanicsWithValue(t, refusal, func() { api.Handler() })
		// A caller that recovered gets the same refusal, never a document
		// the closing pass did not finish.
		assert.PanicsWithValue(t, refusal, func() { api.Handler() })
		assert.PanicsWithValue(t, refusal, func() { _, _ = api.OpenAPI() })
	})

	t.Run("after Handler", func(t *testing.T) {
		api := New(discard, Services{})
		api.Handler()
		assert.PanicsWithValue(t, "httpapi: testLate registered after the API was served or exported", func() {
			huma.Register(api.Member(), huma.Operation{OperationID: "testLate", Method: http.MethodGet, Path: "/test-late"}, ok)
		})
	})
}

func TestCurrentSessionHTTP(t *testing.T) {
	service := &fakeSessions{}
	api := New(discard, Services{Session: service})
	for i, role := range []account.Role{account.RoleMember, account.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			service.identity = session.Identity{User: account.User{ID: 42, Email: "admin@example.com", Role: role}, Access: access.Member, TOTPRequired: role == account.RoleAdmin, EmailVerified: role == account.RoleMember}
			request := httptest.NewRequest(http.MethodGet, "/api/v0/sessions/current", nil)
			request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "private-cookie-secret"})
			response := httptest.NewRecorder()

			api.Handler().ServeHTTP(response, request)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			data := decodeJSON(t, response.Body.Bytes())["data"]
			assert.Equal(t, map[string]any{"email": "admin@example.com", "role": string(role), "totpRequired": role == account.RoleAdmin, "emailVerified": role == account.RoleMember}, data)
			assert.Equal(t, "private-cookie-secret", service.currentSecret)
			assert.Equal(t, i+1, service.currentCalls)
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assert.Empty(t, response.Result().Cookies())
			assert.NotContains(t, response.Body.String(), "private-cookie-secret")
		})
	}
}

func TestAccessBeforeValidation(t *testing.T) {
	api := New(discard, Services{})
	called := false
	huma.Register(api.Member(), huma.Operation{OperationID: "testProtectedWrite", Method: http.MethodPost, Path: "/protected-write"}, func(_ context.Context, _ *struct {
		Body struct {
			Required string `json:"required"`
		}
	}) (*output[healthStatus], error) {
		called = true
		return respondData(healthStatus{Status: "ok"}), nil
	})
	request := httptest.NewRequest(http.MethodPost, "/api/v0/protected-write", bytes.NewBufferString("{"))
	request.Header.Set("Origin", "http://"+request.Host)
	request.Header.Set("Content-Type", jsonContentType)
	response := httptest.NewRecorder()

	api.Handler().ServeHTTP(response, request)

	require.Equal(t, http.StatusUnauthorized, response.Code)
	assert.Equal(t, problemPrefix+"unauthenticated", decodeJSON(t, response.Body.Bytes())["type"])
	assert.False(t, called)
}

func TestAccessStorageFailure(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	service := &fakeSessions{currentErr: errors.New("session storage unavailable")}
	api := New(logger, Services{Session: service})
	huma.Register(api.Member(), huma.Operation{OperationID: "testMemberRead", Method: http.MethodGet, Path: "/member-read"}, func(context.Context, *struct{}) (*output[healthStatus], error) {
		return respondData(healthStatus{Status: "ok"}), nil
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v0/member-read", nil)
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "private-cookie-secret"})
	response := httptest.NewRecorder()

	api.Handler().ServeHTTP(response, request)

	require.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Equal(t, problemPrefix+"internal-error", decodeJSON(t, response.Body.Bytes())["type"])
	assert.Empty(t, response.Result().Cookies(), "keep the cookie so the request can be retried")
	assert.Contains(t, logs.String(), "session storage unavailable")
	assert.NotContains(t, logs.String(), "private-cookie-secret")
	assert.NotContains(t, response.Body.String(), "session storage unavailable")
}

func TestAccessDeclarations(t *testing.T) {
	doc := New(discard, Services{}).document()
	for _, op := range []*huma.Operation{
		doc.Paths["/health"].Get,
		doc.Paths["/setup"].Get, doc.Paths["/setup"].Post,
		doc.Paths["/sessions"].Post,
	} {
		require.NotNil(t, op)
		assert.Equal(t, access.Public, operationAccess(op), op.OperationID)
	}
	current := doc.Paths["/sessions/current"].Get
	require.NotNil(t, current)
	assert.Equal(t, access.Enrollment, operationAccess(current))
	assert.Equal(t, "getCurrentSession", current.OperationID)
	assert.Equal(t, []map[string][]string{{sessionSecuritySchemeName: {}}}, current.Security)
	assert.NotNil(t, current.Responses[strconv.Itoa(http.StatusOK)])
	assert.Equal(t, unauthenticatedProblem(), examplesAt(doc, current, http.StatusUnauthorized)["unauthenticated"])
	scheme := doc.Components.SecuritySchemes[sessionSecuritySchemeName]
	require.NotNil(t, scheme)
	assert.Equal(t, "cookie", scheme.In)
	assert.Equal(t, "apiKey", scheme.Type)
	assert.Equal(t, sessionCookieName, scheme.Name)
	result := doc.Components.Schemas.Map()["CurrentSession"]
	require.NotNil(t, result)
	assert.ElementsMatch(t, []string{"email", "role", "totpRequired", "emailVerified"}, result.Required)
	require.NotNil(t, result.Properties["role"])
	assert.ElementsMatch(t, []any{"member", "admin"}, result.Properties["role"].Enum)
}

// Every operation that needs more than enrollment access documents the
// 403 totp-required that [withAccess] answers an administrator without
// two-factor authentication, beside its own 403s; the others do not.
func TestEnrollmentAccessDocumented(t *testing.T) {
	doc := New(discard, Services{}).document()

	var enrollment []string
	for _, op := range operations(doc) {
		examples := examplesAt(doc, op, http.StatusForbidden)
		if operationAccess(op) > access.Enrollment {
			assert.Equal(t, totpRequiredProblem(), examples["totpRequired"], op.OperationID)
			continue
		}
		assert.NotContains(t, examples, "totpRequired", op.OperationID)
		if operationAccess(op) == access.Enrollment {
			enrollment = append(enrollment, op.OperationID)
		}
	}
	assert.ElementsMatch(t, []string{
		"getCurrentSession", "deleteCurrentSession", "getTOTPStatus", "startTOTPEnrollment",
		"cancelTOTPEnrollment", "checkTOTPEnrollmentCode", "finishTOTPEnrollment", "showWaitingTOTPBackupCodes",
	}, enrollment)

	// Turning off keeps its own refusal beside it.
	assert.Contains(t, examplesAt(doc, doc.Paths[totpPath+"/disable"].Post, http.StatusForbidden), "totpDisableForbidden")
}
