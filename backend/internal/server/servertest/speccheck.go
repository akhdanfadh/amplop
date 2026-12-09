package servertest

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"slices"
	"sync"
	"testing"
	"uuid"

	"github.com/danielgtaylor/huma/v2"
	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	"github.com/getkin/kin-openapi/routers"
	"github.com/getkin/kin-openapi/routers/gorillamux"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/server"
)

// problemContentType is the media type of every error amplop sends (RFC
// 9457).
const problemContentType = "application/problem+json"

// apiSpec is the API spec the server exports, read for checking answers
// and handed out by [Spec].
type apiSpec struct {
	// doc is the spec with every reference followed.
	doc    *openapi3.T
	router routers.Router
	// problem is the schema of an error with no operation, e.g. a 404 for
	// an unknown address.
	problem *openapi3.Schema
	// contractPaths are Huma's own routes that serve the spec and its
	// docs, which the spec does not list.
	contractPaths []string
}

// programSpec returns the API spec, built in memory once per program from
// what [server.Contract] returns, as amplop export-openapi writes it.
var programSpec = sync.OnceValues(func() (*apiSpec, error) {
	data, err := server.Contract(slog.New(slog.DiscardHandler))
	if err != nil {
		return nil, err
	}
	doc, err := openapi3.NewLoader().LoadFromData(data)
	if err != nil {
		return nil, err
	}
	// patternDescription is Huma's own keyword beside pattern, which
	// kin-openapi refuses unless told.
	if err := doc.Validate(context.Background(), openapi3.AllowExtraSiblingFields("patternDescription")); err != nil {
		return nil, err
	}
	// gorillamux, unlike kin-openapi's legacy router, matches a server
	// given as a path alone, e.g. /api/v0.
	router, err := gorillamux.NewRouter(doc)
	if err != nil {
		return nil, err
	}
	problem := doc.Components.Schemas["Problem"]
	if problem == nil || len(doc.Servers) != 1 {
		return nil, errors.New("servertest: the API spec has no Problem schema or not one server")
	}
	// kin-openapi has no decoder for HTML bodies, e.g. a message's body;
	// its schema is a plain string, so the text is the value.
	openapi3filter.RegisterBodyDecoder("text/html", openapi3filter.PlainBodyDecoder)
	// kin-openapi checks only the byte, date, and date-time formats by
	// itself. The standard library's parsers hold two more formats whose
	// values amplop makes.
	openapi3.DefineStringFormatValidator("uuid", openapi3.NewCallbackValidator(func(value string) error {
		_, err := uuid.Parse(value)
		return err
	}))
	openapi3.DefineStringFormatValidator("uri", openapi3.NewCallbackValidator(validateURI))

	prefix := doc.Servers[0].URL
	defaults := huma.DefaultConfig("", "")
	contractPaths := []string{prefix + defaults.DocsPath}
	// Huma serves the spec at OpenAPIPath with each of these endings
	// (NewAPI in Huma's api.go), and nothing under them.
	for _, ending := range []string{".json", "-3.0.json", ".yaml", "-3.0.yaml"} {
		contractPaths = append(contractPaths, prefix+defaults.OpenAPIPath+ending)
	}
	return &apiSpec{
		doc:           doc,
		router:        router,
		problem:       problem.Value,
		contractPaths: contractPaths,
	}, nil
})

// Spec returns the API spec the server exports, the one [SpecCheck]
// checks answers against, with every reference followed, e.g. for a test
// that asks every operation the spec lists. It fails the test if the spec
// cannot be read. Every test of the program shares it: read it only.
func Spec(t testing.TB) *openapi3.T {
	t.Helper()
	spec, err := programSpec()
	require.NoError(t, err, "read the API spec")
	return spec.doc
}

// reporter is the part of [testing.TB] a check reports a failure to.
type reporter interface {
	Helper()
	Errorf(format string, args ...any)
}

// SpecCheck returns a RoundTripper that sends each request with next and
// checks the answer against the API spec the server exports, failing t
// with what does not match. The answer reaches the caller either way.
//
// It checks answers to amplop's operations against the operation's
// response for the status, with its headers and body, including uuid and
// uri values. It fails on a status the operation does not list; an answer
// with a status kin-openapi does not check (301, 304, 307, 308) fails the
// same way. A problem's status member must be the answer's status.
// An answer at a path the server keeps for the API ([httpapi.IsAPIPath])
// that no operation sends, e.g. a 404 for an unknown address or any
// answer to a HEAD request, which no operation takes, must be a problem;
// an answer to HEAD has no body, so only its Content-Type says so. It
// skips pages outside the API and the routes that serve the spec and its
// docs. It does not check idn-email or uri-reference values: the
// server's own rule for addresses is what a check would have to repeat,
// and almost any text is a URI reference.
//
// It also fails an answer of 500, the server's answer to an error no
// handler mapped, unless the request expects it ([ExpectStatus]): an
// operation lists 500, so the spec alone passes one, but it is never the
// right answer to a request the test did not set up to fail.
//
// A check runs while its test runs: an answer comes only from a server
// the test started, which stops in the test's cleanups. A request sent
// from a goroutine that outlives its test fails to connect.
func SpecCheck(t testing.TB, next http.RoundTripper) http.RoundTripper {
	return specCheck{report: t, next: next}
}

// specCheck is [SpecCheck]'s RoundTripper.
type specCheck struct {
	report reporter
	next   http.RoundTripper
}

// CloseIdleConnections closes the idle connections of the transport it
// wraps, which [http.Client.CloseIdleConnections] calls.
func (s specCheck) CloseIdleConnections() {
	closeIdle(s.next)
}

func (s specCheck) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := s.next.RoundTrip(r)
	if err != nil {
		return resp, err
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close() //nolint:errcheck // Read in full: a failed close loses nothing.
	resp.Body = io.NopCloser(bytes.NewReader(body))
	if err != nil {
		return resp, err
	}
	if err := errors.Join(validateAnswer(r, resp, body), validateExpected(r, resp)); err != nil {
		s.report.Helper()
		s.report.Errorf("%s %s answered %d against the API spec: %v\nbody: %s", r.Method, r.URL.Path, resp.StatusCode, err, body)
	}
	return resp, nil
}

// mustExpect are the statuses [SpecCheck] fails unless the request
// expects them.
var mustExpect = []int{http.StatusInternalServerError}

// expectedKey is the request context's key for the statuses
// [ExpectStatus] adds.
type expectedKey struct{}

// ExpectStatus returns a copy of r that expects an answer of status, so
// [SpecCheck] passes one where it fails it by default: a 500, e.g. for a
// test that breaks the database on purpose. Only that request expects
// it: a 500 to another request of the same test still fails the test.
// The spec's own check of the answer stays.
func ExpectStatus(r *http.Request, status int) *http.Request {
	expected, _ := r.Context().Value(expectedKey{}).([]int)
	expected = append(slices.Clip(expected), status)
	return r.WithContext(context.WithValue(r.Context(), expectedKey{}, expected))
}

// validateExpected returns an error if resp has a status r must expect
// and does not, or nil.
func validateExpected(r *http.Request, resp *http.Response) error {
	if !slices.Contains(mustExpect, resp.StatusCode) {
		return nil
	}
	expected, _ := r.Context().Value(expectedKey{}).([]int)
	if slices.Contains(expected, resp.StatusCode) {
		return nil
	}
	return fmt.Errorf("an answer of %d to a request that does not expect one; a test that means it marks the request with servertest.ExpectStatus", resp.StatusCode)
}

// validateAnswer returns why resp, with body, the answer to r, does not
// match the API spec, or nil if it does or the spec does not cover it.
func validateAnswer(r *http.Request, resp *http.Response, body []byte) error {
	spec, err := programSpec()
	if err != nil {
		return fmt.Errorf("read the API spec: %w", err)
	}
	if !httpapi.IsAPIPath(r.URL.Path) || slices.Contains(spec.contractPaths, r.URL.Path) {
		return nil
	}

	route, params, err := spec.router.FindRoute(r)
	if err != nil {
		return validateProblem(spec, r, resp, body)
	}
	if slices.Contains(uncheckedStatuses, resp.StatusCode) {
		return validateListed(route.Operation, resp)
	}
	err = openapi3filter.ValidateResponse(r.Context(), &openapi3filter.ResponseValidationInput{
		RequestValidationInput: &openapi3filter.RequestValidationInput{Request: r, PathParams: params, Route: route},
		Status:                 resp.StatusCode,
		Header:                 resp.Header,
		Body:                   io.NopCloser(bytes.NewReader(body)),
		Options:                &openapi3filter.Options{IncludeResponseStatus: true, MultiError: true},
	})
	if err != nil {
		return err
	}
	if mediaType(resp) != problemContentType {
		return nil
	}
	return validateProblemStatus(resp, body)
}

// ListedProblemTypes returns the [ProblemTypes] of the operation r asks
// for, at status, and an error when no operation takes r.
//
// DESIGN: [SpecCheck] judges an answer's status, headers, and schema, not
// its problem type, since an operation's own type needs no example unless
// a client compares it. A test that expects a problem the operation
// documents, e.g. one sent from outside its handler, asks for this.
func ListedProblemTypes(r *http.Request, status int) ([]string, error) {
	spec, err := programSpec()
	if err != nil {
		return nil, fmt.Errorf("read the API spec: %w", err)
	}
	route, _, err := spec.router.FindRoute(r)
	if err != nil {
		return nil, err
	}
	return ProblemTypes(route.Operation, status), nil
}

// ProblemTypes returns the problem types op shows as examples at status,
// its single example's and each named one's, reading a shared example
// where op refers to one; none when op lists no problem at status. op is
// an operation of [Spec].
func ProblemTypes(op *openapi3.Operation, status int) []string {
	response := op.Responses.Status(status)
	if response == nil || response.Value == nil {
		return nil
	}
	media := response.Value.Content.Get(problemContentType)
	if media == nil {
		return nil
	}
	var types []string
	add := func(value any) {
		if problem, ok := value.(map[string]any); ok {
			if typ, ok := problem["type"].(string); ok {
				types = append(types, typ)
			}
		}
	}
	add(media.Example)
	// The loader has followed each reference to components/examples.
	for _, example := range media.Examples {
		if example != nil && example.Value != nil {
			add(example.Value.Value)
		}
	}
	return types
}

// uncheckedStatuses are the statuses whose answers kin-openapi's
// ValidateResponse passes without a look (openapi3filter's
// validate_response.go).
var uncheckedStatuses = []int{http.StatusMovedPermanently, http.StatusNotModified, http.StatusTemporaryRedirect, http.StatusPermanentRedirect}

// validateListed returns an error unless op lists resp's status.
func validateListed(op *openapi3.Operation, resp *http.Response) error {
	if listed := op.Responses.Status(resp.StatusCode); listed == nil || listed.Value == nil {
		return fmt.Errorf("the operation does not list status %d", resp.StatusCode)
	}
	return nil
}

// validateProblem returns why resp, with body, the answer to r, is not a
// problem as the spec's schema describes it, with the answer's status, or
// nil if it is. An answer to HEAD has no body (RFC 9110, section 9.3.2),
// so only its Content-Type is checked.
func validateProblem(spec *apiSpec, r *http.Request, resp *http.Response, body []byte) error {
	if mediaType(resp) != problemContentType {
		return fmt.Errorf("an answer no operation sends has Content-Type %q, not %s", resp.Header.Get("Content-Type"), problemContentType)
	}
	if r.Method == http.MethodHead {
		return nil
	}
	var value any
	if err := json.Unmarshal(body, &value); err != nil {
		return fmt.Errorf("an answer no operation sends is not JSON: %w", err)
	}
	if err := spec.problem.VisitJSON(value, openapi3.MultiErrors(), openapi3.EnableJSONSchema2020()); err != nil {
		return err
	}
	return validateProblemStatus(resp, body)
}

// validateProblemStatus returns an error if the problem in body names
// another status than resp's (RFC 9457 section 3.1.2).
func validateProblemStatus(resp *http.Response, body []byte) error {
	var problem struct{ Status int }
	if err := json.Unmarshal(body, &problem); err != nil {
		return fmt.Errorf("a problem that is not JSON: %w", err)
	}
	if problem.Status != resp.StatusCode {
		return fmt.Errorf("a problem whose status member is %d, not the answer's %d", problem.Status, resp.StatusCode)
	}
	return nil
}

// mediaType returns resp's media type without parameters, or "" if it
// has none or it does not parse.
func mediaType(resp *http.Response) string {
	value, _, err := mime.ParseMediaType(resp.Header.Get("Content-Type"))
	if err != nil {
		return ""
	}
	return value
}

// validateURI returns an error unless value is an absolute URI, which the
// uri format means (JSON Schema validation, section 7.3.5).
func validateURI(value string) error {
	parsed, err := url.Parse(value)
	if err != nil {
		return err
	}
	if !parsed.IsAbs() {
		return fmt.Errorf("%q is not an absolute URI", value)
	}
	return nil
}
