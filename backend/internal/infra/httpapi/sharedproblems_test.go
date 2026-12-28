package httpapi

import (
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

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
func examplesAt(doc *huma.OpenAPI, op *huma.Operation, status int) map[string]*Problem {
	examples := map[string]*Problem{}
	response := responseAt(doc, op, status)
	if response == nil {
		return examples
	}
	media := response.Content[ProblemContentType]
	if media == nil {
		return examples
	}
	if p, ok := media.Example.(*Problem); ok {
		examples[""] = p
	}
	for name, example := range media.Examples {
		if example.Ref != "" {
			example = doc.Components.Examples[strings.TrimPrefix(example.Ref, "#/components/examples/")]
		}
		if p, ok := example.Value.(*Problem); ok {
			examples[name] = p
		}
	}
	return examples
}

// Each operation lists every shared problem its rules give it, named after
// its type and summarized by its row, and no other.
func TestSharedProblems(t *testing.T) {
	doc := sampleDoc()

	for _, s := range sampleShared() {
		if s.listed == nil {
			continue
		}
		name := exampleName(s.problem)
		if example := doc.Components.Examples[name]; assert.NotNil(t, example, name) {
			assert.Equal(t, s.summary, example.Summary, name)
		}
		for _, op := range operations(doc) {
			examples := examplesAt(doc, op, s.problem.Status)
			if !s.listed(op) {
				assert.NotContains(t, examples, name, op.OperationID)
				continue
			}
			assert.Equal(t, s.problem, examples[name], "%s, %d", op.OperationID, s.problem.Status)
		}
	}
}

// A response keeps the operation's own description, which says that shared
// problems join its own; one the operation does not answer itself is
// described by its only shared problem's summary, or as several shared
// problems.
func TestSharedDescriptions(t *testing.T) {
	doc := sampleDoc()
	adminWrite := doc.Paths[sampleAdminPath].Put
	publicWrite := doc.Paths[samplePublicWritePath].Post

	assert.Equal(t, "Something unexpected failed on amplop's side.", responseAt(doc, adminWrite, http.StatusInternalServerError).Description)
	assert.Equal(t, mixedDescription, responseAt(doc, adminWrite, http.StatusForbidden).Description)
	assert.Equal(t, sampleRefused().Detail+" "+sharedAlsoDescription, responseAt(doc, publicWrite, http.StatusForbidden).Description)
}

// A status only one shared problem answers, and the operation does not
// answer itself, refers to that problem's response; one that mixes
// problems is written in the operation, each shared one a reference.
func TestSharedResponses(t *testing.T) {
	doc := sampleDoc()
	publicRead := doc.Paths[samplePublicReadPath].Get
	publicWrite := doc.Paths[samplePublicWritePath].Post

	assert.Equal(t, "#/components/responses/InternalError", publicRead.Responses["500"].Ref)
	busy := doc.Components.Responses["ServiceBusy"]
	require.NotNil(t, busy)
	assert.NotNil(t, busy.Headers[RetryAfterHeader], "a 503 says when to try again")

	throttled := publicWrite.Responses["429"]
	require.NotNil(t, throttled)
	assert.Empty(t, throttled.Ref)
	assert.NotNil(t, throttled.Headers[RetryAfterHeader])
	examples := throttled.Content[ProblemContentType].Examples
	assert.Equal(t, "#/components/examples/tooManyRequests", examples["tooManyRequests"].Ref)
	own, ok := examples["sampleThrottled"].Value.(*Problem)
	require.True(t, ok, "an operation's own example is named after its type")
	assert.Equal(t, sampleThrottledType, own.Type)
}

// Huma refuses a parameter that does not parse even when an operation
// skips its checks, so an operation that skips them, and lists no 422,
// takes only strings, which always parse, as [mayRefuseInput] holds.
func TestMayRefuseInput(t *testing.T) {
	doc := sampleDoc()

	skipping := 0
	for _, op := range operations(doc) {
		if !op.SkipValidateParams {
			continue
		}
		skipping++
		for _, param := range op.Parameters {
			assert.Equal(t, huma.TypeString, param.Schema.Type, "%s, %s", op.OperationID, param.Name)
		}
		assert.Nil(t, op.Responses[strconv.Itoa(http.StatusUnprocessableEntity)], op.OperationID)
	}
	assert.NotZero(t, skipping, "no operation skips its parameter checks: the test checks nothing")
}

// listedExamples returns the name of each example op's response at each
// status shows, sorted, the shared ones' read through their references; an
// example set alone is named after its type, as the contract would name it
// beside others.
func listedExamples(doc *huma.OpenAPI, op *huma.Operation) map[string][]string {
	listed := map[string][]string{}
	for status := range op.Responses {
		code, err := strconv.Atoi(status)
		if err != nil {
			listed[status] = nil
			continue
		}
		names := []string{}
		for name, p := range examplesAt(doc, op, code) {
			if name == "" {
				name = exampleName(p)
			}
			names = append(names, name)
		}
		slices.Sort(names)
		listed[status] = names
	}
	return listed
}

// One operation of each kind lists exactly these statuses and problems,
// written out by hand, so a shared problem's rule that names the wrong
// operations fails here even though the table agrees with itself.
func TestListedStatuses(t *testing.T) {
	doc := sampleDoc()
	none := []string{}
	body := map[string][]string{
		"400": {"invalidRequest"}, "408": {"requestTimeout"},
		"413": {"requestTooLarge"}, "415": {"unsupportedMediaType"},
	}
	withBody := func(statuses map[string][]string) map[string][]string {
		maps.Copy(statuses, body)
		return statuses
	}

	for _, c := range []struct {
		name     string
		op       *huma.Operation
		statuses map[string][]string
	}{
		{"the health check", doc.Paths[healthPath].Get, map[string][]string{
			"200": none,
			"403": {"fetchDestinationRefused"},
			"500": {"internalError"},
			"503": {"serviceBusy"},
		}},
		{"the ready check", doc.Paths[readyPath].Get, map[string][]string{
			"200": none,
			"403": {"fetchDestinationRefused"},
			"500": {"internalError"},
			"503": {"serviceBusy", "stopping", "updating"},
		}},
		{"a public read", doc.Paths[samplePublicReadPath].Get, map[string][]string{
			"200": none,
			"403": {"fetchDestinationRefused"},
			"500": {"internalError"},
			"503": {"serviceBusy", "updating"},
		}},
		{"a public write", doc.Paths[samplePublicWritePath].Post, withBody(map[string][]string{
			"201": none,
			"401": {"sampleWrong"},
			"403": {"crossOriginRequest", "fetchDestinationRefused", "sampleRefused"},
			"422": {"validationError"},
			"429": {"sampleThrottled", "tooManyRequests"},
			"500": {"internalError"},
			"503": {"serviceBusy", "updating"},
		})},
		{"an enrollment read", doc.Paths[sampleEnrollmentPath].Get, map[string][]string{
			"200": none,
			"401": {"unauthenticated"},
			"403": {"fetchDestinationRefused"},
			"500": {"internalError"},
			"503": {"serviceBusy", "updating"},
		}},
		{"a member read with a path parameter", doc.Paths[sampleMemberPath].Get, map[string][]string{
			"200": none,
			"401": {"unauthenticated"},
			"403": {"fetchDestinationRefused", "sampleEnroll"},
			"404": {"sampleNotFound"},
			"422": {"validationError"},
			"500": {"internalError"},
			"503": {"serviceBusy", "updating"},
		}},
		{"a member write with a body", doc.Paths[sampleMemberPath].Patch, withBody(map[string][]string{
			"200": none,
			"401": {"unauthenticated"},
			"403": {"crossOriginRequest", "fetchDestinationRefused", "sampleEnroll"},
			"404": {"sampleNotFound"},
			"422": {"validationError"},
			"500": {"internalError"},
			"503": {"serviceBusy", "updating"},
		})},
		{"an administrator write", doc.Paths[sampleAdminPath].Put, withBody(map[string][]string{
			"200": none,
			"401": {"unauthenticated"},
			"403": {"crossOriginRequest", "fetchDestinationRefused", "sampleAdminOnly", "sampleEnroll"},
			"422": {"sampleRejected", "validationError"},
			"500": {"internalError"},
			"503": {"serviceBusy", "updating"},
		})},
		{"a redirect", doc.Paths[sampleRedirectPath].Get, map[string][]string{
			"303": none,
			"403": {"fetchDestinationRefused"},
			"500": {"internalError"},
			"503": {"serviceBusy", "updating"},
		}},
	} {
		require.NotNil(t, c.op, c.name)
		assert.Equal(t, c.statuses, listedExamples(doc, c.op), c.name)
	}
}
