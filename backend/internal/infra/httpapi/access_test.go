package httpapi

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
)

// fakeChecker answers every session cookie with caller, or refuses
// with err. asked, when set, receives the cookie's value.
type fakeChecker struct {
	caller Caller
	err    error
	asked  *string
}

func (c fakeChecker) Check(ctx context.Context, secret string, _ access.Level) (Caller, context.Context, error) {
	if c.asked != nil {
		*c.asked = secret
	}
	return c.caller, ctx, c.err
}

// memberCheck answers every session cookie with member 42.
var memberCheck = fakeChecker{caller: Caller{MemberID: memberid.From(42)}}

// jsonContentType is the media type of a JSON request body.
const jsonContentType = "application/json"

// requestAuthenticated sends a signed-in request with a same-origin write
// source, and body as JSON unless it is empty.
func requestAuthenticated(api *API, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "/api/v0"+path, strings.NewReader(body))
	request.Header.Set("Origin", "http://"+request.Host)
	if body != "" {
		request.Header.Set("Content-Type", jsonContentType)
	}
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "session-secret"})
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	return response
}

// An operation outside every group would run without the access check, so
// the closing pass refuses it. Registration ends at the first Handler call.
func TestAccessNoLevel(t *testing.T) {
	ok := func(context.Context, *struct{}) (*Output[healthStatus], error) {
		return Data(healthStatus{Status: "ok"}), nil
	}

	t.Run("outside every group", func(t *testing.T) {
		api := New(discard, nil, Services{})
		huma.Register(api.api, huma.Operation{OperationID: "testUngrouped", Method: http.MethodGet, Path: "/test-ungrouped"}, ok)
		const refusal = "httpapi: no access level, registered outside every group: testUngrouped"
		assert.PanicsWithValue(t, refusal, func() { api.Handler() })
		// A caller that recovered gets the same refusal, never a document
		// the closing pass did not finish.
		assert.PanicsWithValue(t, refusal, func() { api.Handler() })
		assert.PanicsWithValue(t, refusal, func() { _, _ = api.OpenAPI() })
	})

	t.Run("after Handler", func(t *testing.T) {
		api := New(discard, nil, Services{})
		api.Handler()
		assert.PanicsWithValue(t, "httpapi: testLate registered after the API was served or exported", func() {
			huma.Register(api.Member(), huma.Operation{OperationID: "testLate", Method: http.MethodGet, Path: "/test-late"}, ok)
		})
	})
}

func TestAccessBeforeValidation(t *testing.T) {
	api := New(discard, nil, Services{})
	called := false
	huma.Register(api.Member(), huma.Operation{OperationID: "testProtectedWrite", Method: http.MethodPost, Path: "/protected-write"}, func(_ context.Context, _ *struct {
		Body struct {
			Required string `json:"required"`
		}
	}) (*Output[healthStatus], error) {
		called = true
		return Data(healthStatus{Status: "ok"}), nil
	})
	request := httptest.NewRequest(http.MethodPost, "/api/v0/protected-write", bytes.NewBufferString("{"))
	request.Header.Set("Origin", "http://"+request.Host)
	request.Header.Set("Content-Type", jsonContentType)
	response := httptest.NewRecorder()

	api.Handler().ServeHTTP(response, request)

	require.Equal(t, http.StatusUnauthorized, response.Code)
	assert.Equal(t, ProblemPrefix+"unauthenticated", decodeJSON(t, response.Body.Bytes())["type"])
	assert.False(t, called)
}

func TestAccessStorageFailure(t *testing.T) {
	var logs bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&logs, nil))
	api := New(logger, fakeChecker{err: errors.New("session storage unavailable")}, Services{})
	huma.Register(api.Member(), huma.Operation{OperationID: "testMemberRead", Method: http.MethodGet, Path: "/member-read"}, func(context.Context, *struct{}) (*Output[healthStatus], error) {
		return Data(healthStatus{Status: "ok"}), nil
	})
	request := httptest.NewRequest(http.MethodGet, "/api/v0/member-read", nil)
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "private-cookie-secret"})
	response := httptest.NewRecorder()

	api.Handler().ServeHTTP(response, request)

	require.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Equal(t, ProblemPrefix+"internal-error", decodeJSON(t, response.Body.Bytes())["type"])
	assert.Empty(t, response.Result().Cookies(), "keep the cookie so the request can be retried")
	assert.Contains(t, logs.String(), "session storage unavailable")
	assert.NotContains(t, logs.String(), "private-cookie-secret")
	assert.NotContains(t, response.Body.String(), "session storage unavailable")
}
