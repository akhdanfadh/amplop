package identityapi

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// discard silences request logs in tests that do not inspect them.
var discard = slog.New(slog.DiscardHandler)

// sessionCookieName is the kit's session cookie's name.
var sessionCookieName = httpapi.ClearedSessionCookie().Name

// newAPI returns the kit with identity's operations, which ask services.
func newAPI(logger *slog.Logger, services Services) *httpapi.API {
	api := httpapi.New(logger, services.Checker(), httpapi.Options{Now: services.Now})
	Register(api, services)
	return api
}

// document ends api's registration and returns its OpenAPI document.
func document(t *testing.T, api *httpapi.API) *huma.OpenAPI {
	t.Helper()
	_, err := api.OpenAPI()
	require.NoError(t, err)
	return api.Public().OpenAPI()
}

// operations returns every operation in doc.
func operations(doc *huma.OpenAPI) []*huma.Operation {
	var ops []*huma.Operation
	for _, item := range doc.Paths {
		for _, op := range []*huma.Operation{item.Get, item.Put, item.Post, item.Delete, item.Options, item.Head, item.Patch, item.Trace} {
			if op != nil {
				ops = append(ops, op)
			}
		}
	}
	return ops
}

// levelOf returns op's access level as the contract shows it: a public
// operation never answers the kit's 401, and identity's two refusals mark
// the others.
func levelOf(doc *huma.OpenAPI, op *huma.Operation) access.Level {
	if examplesAt(doc, op, http.StatusUnauthorized)["unauthenticated"] == nil {
		return access.Public
	}
	refusals := examplesAt(doc, op, http.StatusForbidden)
	switch {
	case refusals["forbidden"] != nil:
		return access.Admin
	case refusals["totpRequired"] != nil:
		return access.Member
	}
	return access.Enrollment
}

// responseAt returns op's response at status in doc, the shared one in
// components/responses when op refers to it, or nil when op lists none.
func responseAt(doc *huma.OpenAPI, op *huma.Operation, status int) *huma.Response {
	response := op.Responses[strconv.Itoa(status)]
	if response == nil || response.Ref == "" {
		return response
	}
	return doc.Components.Responses[strings.TrimPrefix(response.Ref, "#/components/responses/")]
}

// examplesAt returns the problems op's response at status in doc shows, by
// example name, each shared one read from components/examples. It is
// empty when op lists no response at status.
func examplesAt(doc *huma.OpenAPI, op *huma.Operation, status int) map[string]*httpapi.Problem {
	examples := map[string]*httpapi.Problem{}
	response := responseAt(doc, op, status)
	if response == nil {
		return examples
	}
	media := response.Content[httpapi.ProblemContentType]
	if media == nil {
		return examples
	}
	if p, ok := media.Example.(*httpapi.Problem); ok {
		examples[""] = p
	}
	for name, example := range media.Examples {
		if example.Ref != "" {
			example = doc.Components.Examples[strings.TrimPrefix(example.Ref, "#/components/examples/")]
		}
		if p, ok := example.Value.(*httpapi.Problem); ok {
			examples[name] = p
		}
	}
	return examples
}

func decodeJSON(t *testing.T, data []byte) map[string]any {
	t.Helper()

	var v map[string]any
	require.NoError(t, json.Unmarshal(data, &v), "json = %s", data)
	return v
}

// The rule picks exactly the writes anyone can send without a session.
func TestRateLimitedOperations(t *testing.T) {
	doc := document(t, newAPI(discard, Services{}))

	var limited []string
	for _, op := range operations(doc) {
		examples := examplesAt(doc, op, http.StatusTooManyRequests)
		if levelOf(doc, op) != access.Public || op.Method == http.MethodGet {
			// Only limited operations document the limiter's 429.
			assert.NotContains(t, examples, "tooManyRequests", op.OperationID)
			continue
		}
		limited = append(limited, op.OperationID)

		// Each documents the 429, beside any of its own.
		require.Contains(t, examples, "tooManyRequests", op.OperationID)
		assert.Equal(t, httpapi.ProblemPrefix+"too-many-requests", examples["tooManyRequests"].Type, op.OperationID)
	}
	assert.ElementsMatch(t, []string{
		"createFirstAdmin", "createSession", "createSessionWithCode", "redeemEmailVerification",
		"requestRegistrationLink", "redeemRegistrationLink", "requestPasswordResetLink", "redeemPasswordResetLink",
	}, limited)

	// Sign-in keeps its own throttle example.
	assert.Contains(t, examplesAt(doc, doc.Paths[sessionsPath].Post, http.StatusTooManyRequests), "signInThrottled")
	assert.Contains(t, doc.Components.Schemas.Map()["ProblemType"].Enum, httpapi.ProblemPrefix+"too-many-requests")
}

// The API overview's input example is valid JSON in a fence the docs
// renderer keeps indented.
func TestInputExample(t *testing.T) {
	description := document(t, newAPI(discard, Services{})).Info.Description
	fence := regexp.MustCompile("(?s)(?:`{3,}|~{3,})json\\n(.*?)\\n(?:`{3,}|~{3,})")
	match := fence.FindStringSubmatch(description)

	// The docs renderer needs a JSON language label to preserve indentation.
	require.Len(t, match, 2, "API overview must contain a fenced JSON example")
	assert.True(t, json.Valid([]byte(match[1])), "example must be valid JSON")
	assert.Contains(t, match[1], "\n  \"type\":")
	assert.Contains(t, match[1], "\n    {\"location\":")
}

// sessionSecret is a session cookie's value as amplop makes one: 32 bytes
// in base64url.
var sessionSecret = strings.Repeat("A", 43)

// scriptedSessions is a session storage that holds one live session of the
// account state names, for the two-factor handler tests.
type scriptedSessions struct {
	session.Storage
	state session.IdentityState
}

// ReadSessionIdentity returns the account.
func (s scriptedSessions) ReadSessionIdentity(context.Context, [sha256.Size]byte) (session.IdentityState, error) {
	return s.state, nil
}

// UpdateSession checks a session just used, so the check writes nothing.
func (s scriptedSessions) UpdateSession(_ context.Context, hash [sha256.Size]byte, update func(session.State) (session.Change, error)) error {
	now := microtime.Now()
	_, err := update(session.State{TokenHash: hash, ID: uuid.New(), UserID: s.state.User.ID, CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(time.Hour)})
	return err
}

// DeleteSession lets the session sign out.
func (s scriptedSessions) DeleteSession(context.Context, [sha256.Size]byte) error { return nil }

// signedInAs returns a session service with one live session of the
// account state names.
func signedInAs(state session.IdentityState) *session.Service {
	return session.New(scriptedSessions{state: state}, nil, nil, nil, nil, microtime.Now)
}

// memberState is the account [memberSessions] signs in.
func memberState(role account.Role) session.IdentityState {
	return session.IdentityState{User: account.User{ID: memberid.From(42), Email: "alice@example.com", Role: role}}
}

// memberSessions returns a session service with one session signed in
// without two-factor: a member, or an administrator who still needs it.
func memberSessions(role account.Role) *session.Service {
	return signedInAs(memberState(role))
}

// requestAuthenticated sends a signed-in request with a same-origin write
// source, and body as JSON unless it is empty.
func requestAuthenticated(api *httpapi.API, method, path, body string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(method, "/api/v0"+path, strings.NewReader(body))
	request.Header.Set("Origin", "http://"+request.Host)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	request.AddCookie(&http.Cookie{Name: sessionCookieName, Value: sessionSecret})
	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	return response
}

// assertSessionCookieCleared checks that response clears the session cookie
// when cleared is true, and sets no cookie otherwise.
func assertSessionCookieCleared(t *testing.T, response *httptest.ResponseRecorder, cleared bool) {
	t.Helper()
	cookies := response.Result().Cookies()
	if !cleared {
		assert.Empty(t, cookies)
		return
	}
	require.Len(t, cookies, 1)
	assert.Equal(t, sessionCookieName, cookies[0].Name)
	assert.Empty(t, cookies[0].Value)
	assert.Negative(t, cookies[0].MaxAge)
	// A __Host- cookie is cleared only by one with the same attributes.
	assert.Equal(t, "/", cookies[0].Path)
	assert.True(t, cookies[0].Secure)
	assert.True(t, cookies[0].HttpOnly)
}

// cookieTime is the time of the tests that read a cookie's lifetime, years
// from the real clock, so a lifetime counted by the real clock shows.
var cookieTime = time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)

// cookieClock is the clock that reads [cookieTime].
func cookieClock() time.Time { return cookieTime }
