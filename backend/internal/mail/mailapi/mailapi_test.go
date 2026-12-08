package mailapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
)

// discard silences request logs in tests that do not inspect them.
var discard = slog.New(slog.DiscardHandler)

// sessionCookieName is the kit's session cookie's name.
var sessionCookieName = httpapi.SessionCookie("", 0).Name

// fakeChecker answers a session cookie with caller, or refuses with err.
// asked, when set, receives the cookie's value. It refuses every level but
// member access, which each of mail's operations asks, so an operation
// moved to another group fails its tests.
type fakeChecker struct {
	caller httpapi.Caller
	err    error
	asked  *string
}

func (c fakeChecker) Check(ctx context.Context, secret string, level access.Level) (httpapi.Caller, context.Context, error) {
	if c.asked != nil {
		*c.asked = secret
	}
	if level != access.Member {
		return httpapi.Caller{}, ctx, httpapi.NewProblem(http.StatusForbidden, httpapi.ProblemPrefix+"forbidden",
			"Access denied", "Mail's operations ask member access.")
	}
	return c.caller, ctx, c.err
}

// memberCheck answers every session cookie with member 42.
var memberCheck = fakeChecker{caller: httpapi.Caller{MemberID: memberid.From(42)}}

// newAPI returns the kit with mail's operations, which ask services, and
// checker deciding who calls them.
func newAPI(logger *slog.Logger, checker httpapi.Checker, services Services) *httpapi.API {
	api := httpapi.New(logger, checker, httpapi.Options{})
	Register(api, services, logger)
	return api
}

// document ends api's registration and returns its OpenAPI document.
func document(t *testing.T, api *httpapi.API) *huma.OpenAPI {
	t.Helper()
	_, err := api.OpenAPI()
	require.NoError(t, err)
	return api.Public().OpenAPI()
}

// requestAuthenticated sends a signed-in request with a same-origin write
// source, and body as JSON unless it is empty.
func requestAuthenticated(api *httpapi.API, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, httpapi.Prefix+path, strings.NewReader(body))
	request.Header.Set("Origin", "http://"+request.Host)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: "session-secret"})
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	return response
}

func decodeJSON(t *testing.T, data []byte) map[string]any {
	t.Helper()

	var v map[string]any
	require.NoError(t, json.Unmarshal(data, &v), "json = %s", data)
	return v
}
