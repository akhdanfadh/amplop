package identityapi

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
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
