// Package httpapi is the HTTP kit each area registers its operations on:
// the router, a group per access level with its access check, the shared
// middleware, and the problems and answers every operation uses.
package httpapi

import (
	"encoding/json"
	"encoding/json/jsontext"
	jsonv2 "encoding/json/v2"
	"log/slog"
	"net/http"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
	"github.com/gin-gonic/gin"

	"amplop/internal/util/access"
	"amplop/internal/util/microtime"
)

const schemaTitle = "amplop"
const schemaVersion = "0.0.0"

// Prefix starts the path of every operation.
const Prefix = "/api/v0"

// API serves amplop's HTTP operations and describes them as OpenAPI.
type API struct {
	router  *gin.Engine
	api     huma.API
	checker Checker
	// refusals are from [API.AddRefusal].
	refusals []sharedProblem
	timeout  time.Duration
	// accessText and inputExample are the overview's additions, from
	// [API.DescribeAccess] and [API.DescribeInputExample].
	accessText   string
	inputExample string
	groups       map[access.Level]huma.API
	// closeOnce runs [API.close] once; closed is true from its start.
	closeOnce func()
	closed    atomic.Bool
	// noRoute answers a request no operation takes.
	noRoute gin.HandlerFunc
	// updating is [Options.Updating], and stopping is true from
	// [API.BeginStop] on; the ready check reads both.
	updating bool
	stopping atomic.Bool
}

// Options holds the kit's own settings. The zero value is amplop's.
type Options struct {
	// Now is the clock httpapi counts rate limits by. Nil is [microtime.Now].
	Now func() time.Time
	// RequestTimeout bounds each request's work, e.g. its database queries;
	// a request still working then answers 503. Zero or less is amplop's
	// own limit; only a test sets another.
	RequestTimeout time.Duration
	// HealthOnly is for a copy that serves no API: only the two health
	// checks answer, with no docs.
	HealthOnly bool
	// Updating is for a copy that is not ready: the ready check, and unless
	// [Options.HealthOnly] is set every address under /api but the health
	// check, answers 503 updating. Register no operation on such a kit: a
	// request to one would be handled.
	Updating bool
}

// New returns the kit with its own operations, the two health checks. logger
// receives the request lines withRequestLog describes: build it with
// [logging.New], so lines logged with a request's context carry its
// request_id. checker decides who may call an operation that needs a
// session. Register every operation before the first [API.Handler] or
// [API.OpenAPI] call, which ends registration: a registration after it
// panics.
func New(logger *slog.Logger, checker Checker, options Options) *API {
	timeout := options.RequestTimeout
	if timeout <= 0 {
		timeout = requestTimeout
	}

	// Tells Huma to construct errors using our problem model.
	configureErrors()

	router := gin.New()
	// A *gin.Context used as a context reads the request's: its values,
	// e.g. the request ID a log line carries, and its cancellation.
	router.ContextWithFallback = true
	// Disable Gin's trust of all proxies.
	router.SetTrustedProxies(nil) //nolint:errcheck // An empty list cannot fail parsing.

	// Request ID runs first so every log line has it. Security headers
	// and no-store come next, so even a rejected or failed request carries
	// them.
	// Recovery runs inside the request log, so a panic is logged as 500.
	// Cross-origin rejection is logged before the timeout wraps the
	// handler's own work.
	router.Use(withRequestID(), withSecurityHeaders(), withNoStore(), withRequestLog(logger), withRecovery(logger), withCrossOrigin(), withTimeout(timeout), withRequestBody())
	router.HandleMethodNotAllowed = true
	// Gin would answer /health/ with a 301 to /health before any
	// middleware runs: no request ID, no log line, and a Location built
	// from the client's X-Forwarded-Prefix. A 404 is plain and logged.
	router.RedirectTrailingSlash = false
	noRoute := handleNoRoute
	if options.Updating && !options.HealthOnly {
		noRoute = handleUpdating
	}
	router.NoRoute(noRoute)
	router.NoMethod(handleNoMethod)
	group := router.Group(Prefix)

	config := huma.DefaultConfig(schemaTitle, schemaVersion)

	// Reject duplicate names, including case aliases, while keeping other JSON
	// decoding rules compatible with Huma's default format.
	jsonFormat := huma.DefaultJSONFormat
	jsonFormat.Unmarshal = func(data []byte, value any) error {
		return jsonv2.Unmarshal(data, value, json.DefaultOptionsV1(), jsontext.AllowDuplicateNames(false))
	}
	config.Formats = map[string]huma.Format{"application/json": jsonFormat, "json": jsonFormat}

	// A relative server URL resolves against wherever the document is
	// served, e.g. https://mail.example.com/api/v0, with no host config.
	config.Servers = []*huma.Server{{URL: Prefix}}

	// No $schema field, Link header, or /schemas route: their URLs follow
	// the request's Host header and break behind a proxy. Clients read
	// schemas from the OpenAPI document instead.
	config.CreateHooks = nil
	config.SchemasPath = ""
	if options.HealthOnly || options.Updating {
		config.DocsPath = ""
		config.OpenAPIPath = ""
	}

	// The callback runs after api is assigned; normalization needs its schemas
	// to format safe input messages before Huma converts the response to JSON.
	var api huma.API
	config.Transformers = []huma.Transformer{func(ctx huma.Context, _ string, value any) (any, error) {
		return normalizeError(api, ctx, value, timeout), nil
	}}

	api = humagin.NewWithGroup(router, group, config)
	now := options.Now
	if now == nil {
		now = microtime.Now
	}
	// One limiter counts a client's requests across every group.
	limiter := newRateLimiter(now)
	a := &API{router: router, api: api, checker: checker, timeout: timeout, noRoute: noRoute, updating: options.Updating}
	// A failed closing pass panics again with the same value on every later
	// call (sync.OnceFunc), so no caller that recovered gets a document it
	// did not finish.
	a.closeOnce = sync.OnceFunc(a.close)
	a.addGroups(limiter)

	a.addSessionScheme()

	registerHealth(a)

	return a
}

// BeginStop makes the ready check answer that the copy is stopping.
func (a *API) BeginStop() {
	a.stopping.Store(true)
}

// SetTrustedProxies sets which peers may supply forwarded client addresses;
// a peer whose address has a zone never may. Call before serving requests;
// nil trusts no proxies.
func (a *API) SetTrustedProxies(cidrs []string) error {
	return a.router.SetTrustedProxies(cidrs)
}

// Handler returns the handler for every registered route. The first call
// ends registration.
func (a *API) Handler() http.Handler {
	a.closeOnce()
	return a.router
}

// OpenAPI returns the document indented, so committed copies diff well.
// The first call ends registration.
func (a *API) OpenAPI() ([]byte, error) {
	a.closeOnce()
	doc, err := json.MarshalIndent(a.api.OpenAPI(), "", "  ")
	if err != nil {
		return nil, err
	}
	return append(doc, '\n'), nil
}

// close ends registration and documents what every operation shares. It
// panics, naming them, when operations were registered outside every
// group: they would run without the access check.
func (a *API) close() {
	a.closed.Store(true)

	doc := a.api.OpenAPI()
	var unchecked []string
	for _, op := range operations(doc) {
		if operationAccess(op) == 0 {
			unchecked = append(unchecked, op.OperationID)
		}
	}
	if len(unchecked) > 0 {
		slices.Sort(unchecked)
		panic("httpapi: no access level, registered outside every group: " + strings.Join(unchecked, ", "))
	}

	// 1. Add the kit's tags and the overview. The problem types table
	// below is appended to the overview and lists tags in the
	// document's order.
	a.addClosingTags()
	doc.Info.Description = a.overview()

	// 2. Document the shared problems, whose examples the problem types
	// below are read from, then the no-store header, which needs every
	// response in place.
	shared := sharedProblems(a.refusals)
	documentSharedProblems(a.api, shared)
	requireRedirectLocations(doc)
	documentNoStore(doc)

	// 3. Document the problem types and append their table.
	registerProblemTypes(a.api, shared)
}

// RequestTimeout returns how long a request may work before it answers 503.
func (a *API) RequestTimeout() time.Duration {
	return a.timeout
}

// AddSchema adds schema to the document as name, for an operation that
// names it only in an extension, which Huma does not follow.
func (a *API) AddSchema(name string, schema *huma.Schema) {
	a.requireOpen(name)
	a.api.OpenAPI().Components.Schemas.Map()[name] = schema
}

// AddSecurityScheme adds scheme to the document as name, for operations
// to list in their security requirements.
func (a *API) AddSecurityScheme(name string, scheme *huma.SecurityScheme) {
	a.requireOpen(name)
	components := a.api.OpenAPI().Components
	if components.SecuritySchemes == nil {
		components.SecuritySchemes = map[string]*huma.SecurityScheme{}
	}
	components.SecuritySchemes[name] = scheme
}

// SetWriteDeadline moves the deadline for writing ctx's response, e.g. for
// a large file to a slow client. A server without write deadlines, e.g. in
// tests, has nothing to move, and nothing happens.
func SetWriteDeadline(ctx huma.Context, deadline time.Time) {
	_ = http.NewResponseController(humagin.Unwrap(ctx).Writer).SetWriteDeadline(deadline)
}

// handleNoRoute replaces Gin's plain-text 404 with Problem Details.
func handleNoRoute(ctx *gin.Context) {
	writeProblem(ctx, requestProblem(http.StatusNotFound))
}

// handleNoMethod replaces Gin's plain-text 405 with Problem Details. Gin
// still sets the Allow header, e.g. "GET".
func handleNoMethod(ctx *gin.Context) {
	writeProblem(ctx, requestProblem(http.StatusMethodNotAllowed))
}

// requireRedirectLocations marks the Location header required on every
// redirect response an operation in doc documents.
//
// DESIGN: Huma documents a header field of an operation's output as
// optional. A redirect without Location sends the browser nowhere (RFC
// 9110, section 15.4), and every redirect amplop answers sets one, so the
// contract says so, and a check of an answer against it fails one that
// does not.
func requireRedirectLocations(doc *huma.OpenAPI) {
	for _, op := range operations(doc) {
		for status, response := range op.Responses {
			if location := response.Headers["Location"]; location != nil && strings.HasPrefix(status, "3") {
				location.Required = true
			}
		}
	}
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
