package identityapi

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
)

// gateStatus is the test operation's answer.
type gateStatus struct {
	Status string `json:"status"`
}

// levelGroup returns api's group of operations that need level.
func levelGroup(api *httpapi.API, level access.Level) huma.API {
	return map[access.Level]huma.API{
		access.Public: api.Public(), access.Enrollment: api.Enrollment(), access.Member: api.Member(), access.Admin: api.Admin(),
	}[level]
}

func TestAccessGate(t *testing.T) {
	member := session.Identity{User: account.User{ID: memberid.From(42), Role: account.RoleMember}, Access: access.Member}
	adminPending := session.Identity{User: account.User{ID: memberid.From(42), Role: account.RoleAdmin}, Access: access.Enrollment, TOTPRequired: true}
	admin := session.Identity{User: account.User{ID: memberid.From(42), Role: account.RoleAdmin}, Access: access.Admin}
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
		{"storage failure", access.Member, member, "test-secret", errors.New("session storage unavailable"), http.StatusInternalServerError, "internal-error"},
	} {
		t.Run(c.name, func(t *testing.T) {
			reference := checkedReference(t)
			service := &fakeSessions{identity: c.identity, reference: reference, currentErr: c.err}
			api := newAPI(discard, Services{Session: service})
			called := false
			huma.Register(levelGroup(api, c.level), huma.Operation{OperationID: "testAccess", Method: http.MethodGet, Path: "/test-access"}, func(ctx context.Context, _ *struct{}) (*httpapi.Output[gateStatus], error) {
				called = true
				if c.level != access.Public {
					assert.Equal(t, c.identity, currentFrom(ctx).Identity)
					assert.Equal(t, httpapi.Caller{MemberID: memberid.From(42), SessionID: reference.ID()}, httpapi.CallerFrom(ctx))
				}
				return httpapi.Data(gateStatus{Status: "ok"}), nil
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
				assert.Equal(t, httpapi.ProblemPrefix+c.typ, decodeJSON(t, response.Body.Bytes())["type"])
				assert.Equal(t, httpapi.ProblemContentType, response.Header().Get("Content-Type"))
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

func TestCurrentSessionHTTP(t *testing.T) {
	service := &fakeSessions{}
	api := newAPI(discard, Services{Session: service})
	for i, role := range []account.Role{account.RoleMember, account.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			service.identity = session.Identity{User: account.User{ID: memberid.From(42), Email: "admin@example.com", Role: role}, Access: access.Member, TOTPRequired: role == account.RoleAdmin, EmailVerified: role == account.RoleMember}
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

func TestAccessDeclarations(t *testing.T) {
	doc := document(t, newAPI(discard, Services{}))
	for _, op := range []*huma.Operation{
		doc.Paths["/health"].Get,
		doc.Paths["/setup"].Get, doc.Paths["/setup"].Post,
		doc.Paths["/sessions"].Post,
	} {
		require.NotNil(t, op)
		assert.Equal(t, access.Public, levelOf(doc, op), op.OperationID)
	}
	current := doc.Paths["/sessions/current"].Get
	require.NotNil(t, current)
	assert.Equal(t, access.Enrollment, levelOf(doc, current))
	assert.Equal(t, "getCurrentSession", current.OperationID)
	assert.Equal(t, []map[string][]string{{httpapi.SessionScheme: {}}}, current.Security)
	assert.NotNil(t, current.Responses[strconv.Itoa(http.StatusOK)])
	assert.Equal(t, httpapi.Unauthenticated(), examplesAt(doc, current, http.StatusUnauthorized)["unauthenticated"])
	scheme := doc.Components.SecuritySchemes[httpapi.SessionScheme]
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
// 403 totp-required that [sessionChecker] answers an administrator without
// two-factor authentication, beside its own 403s; the others do not.
func TestEnrollmentAccessDocumented(t *testing.T) {
	doc := document(t, newAPI(discard, Services{}))

	var enrollment []string
	for _, op := range operations(doc) {
		examples := examplesAt(doc, op, http.StatusForbidden)
		if levelOf(doc, op) > access.Enrollment {
			assert.Equal(t, totpRequiredProblem(), examples["totpRequired"], op.OperationID)
			continue
		}
		assert.NotContains(t, examples, "totpRequired", op.OperationID)
		if levelOf(doc, op) == access.Enrollment {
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
