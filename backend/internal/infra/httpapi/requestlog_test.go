package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestLog(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&out, nil))

	router := New(logger, nil, Options{}).Handler()
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v0/openapi.json?token=secret", nil))

	var entry map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &entry), out.String())

	want := map[string]any{
		"level":  "INFO",
		"msg":    "request",
		"method": http.MethodGet,
		"path":   "/api/v0/openapi.json", // query strings may carry secrets
		"status": float64(http.StatusOK),
	}
	assert.Subset(t, entry, want)
	assert.Contains(t, entry, "duration")
	// No field may hold the query string, which may carry a secret, e.g.
	// the code in Google's sign-in callback.
	assert.NotContains(t, out.String(), "secret")
}

// A request that was only told the copy's state has no line: a health check
// that got its own answer, or a GET that a copy that is not ready did not
// handle. A refused write has one, and so has any other answer to a
// health check.
func TestRequestLogState(t *testing.T) {
	cases := map[string]struct {
		options      Options
		stopping     bool
		method, path string
		dest         string // Sec-Fetch-Dest
		status       int
		logged       bool
	}{
		"a check that the copy is alive has none":            {method: http.MethodGet, path: "/api/v0/health", status: http.StatusOK},
		"a ready check on a ready copy has none":             {method: http.MethodGet, path: "/api/v0/ready", status: http.StatusOK},
		"a ready check on a copy that is not ready has none": {options: Options{Updating: true}, method: http.MethodGet, path: "/api/v0/ready", status: http.StatusServiceUnavailable},
		"a ready check on a stopping copy has none":          {stopping: true, method: http.MethodGet, path: "/api/v0/ready", status: http.StatusServiceUnavailable},
		"a ready check refused in a tab has one":             {method: http.MethodGet, path: "/api/v0/ready", dest: FetchDestDocument, status: http.StatusForbidden, logged: true},
		"a health check with another method has one":         {method: http.MethodHead, path: "/api/v0/health", status: http.StatusMethodNotAllowed, logged: true},
		"a GET on a copy that is not ready has none":         {options: Options{Updating: true}, method: http.MethodGet, path: "/api/v0/setup", status: http.StatusServiceUnavailable},
		"a page load on a copy that is not ready has none":   {options: Options{Updating: true}, method: http.MethodGet, path: "/api/v0/setup", dest: FetchDestDocument, status: http.StatusServiceUnavailable},
		"a write on a copy that is not ready has one":        {options: Options{Updating: true}, method: http.MethodPost, path: "/api/v0/setup", status: http.StatusServiceUnavailable, logged: true},
		"a read of another address has one":                  {method: http.MethodGet, path: "/api/v0/openapi.json", status: http.StatusOK, logged: true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given
			var out bytes.Buffer
			api := New(slog.New(slog.NewTextHandler(&out, nil)), nil, c.options)
			if c.stopping {
				api.BeginStop()
			}
			request := httptest.NewRequest(c.method, c.path, nil)
			request.Header.Set("Sec-Fetch-Site", "same-origin") // or a write is refused before
			if c.dest != "" {
				request.Header.Set("Sec-Fetch-Dest", c.dest)
			}

			// When
			response := httptest.NewRecorder()
			api.Handler().ServeHTTP(response, request)

			// Then
			require.Equal(t, c.status, response.Code)
			assert.Equal(t, c.logged, strings.Contains(out.String(), "msg=request "), out.String())
		})
	}
}

// A request's line is an error for a 500, which amplop did not foresee, and
// a warning for a 429 and any other 5xx.
func TestRequestLogLevel(t *testing.T) {
	cases := map[int]string{
		http.StatusOK:                  "INFO",
		http.StatusNotFound:            "INFO",
		http.StatusTooManyRequests:     "WARN",
		http.StatusInternalServerError: "ERROR",
		http.StatusBadGateway:          "WARN",
		http.StatusServiceUnavailable:  "WARN",
	}
	for status, level := range cases {
		t.Run(http.StatusText(status), func(t *testing.T) {
			var out bytes.Buffer
			router := gin.New()
			router.Use(withRequestLog(slog.New(slog.NewJSONHandler(&out, nil))))
			router.GET("/status", func(ctx *gin.Context) { ctx.Status(status) })

			router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/status", nil))

			var entry map[string]any
			require.NoError(t, json.Unmarshal(out.Bytes(), &entry), out.String())
			assert.Equal(t, level, entry["level"])
		})
	}
}

// A refusal that names no problem and no wait, of a request without a
// client address, has a line with the fields of any other request.
func TestRequestLogBareRefusal(t *testing.T) {
	// Given a router that answers 429 and nothing more.
	var out bytes.Buffer
	router := gin.New()
	router.Use(withRequestLog(slog.New(slog.NewJSONHandler(&out, nil))))
	router.GET("/status", func(ctx *gin.Context) { ctx.Status(http.StatusTooManyRequests) })
	request := httptest.NewRequest(http.MethodGet, "/status", nil)
	request.RemoteAddr = ""

	// When a request arrives.
	router.ServeHTTP(httptest.NewRecorder(), request)

	// Then its line holds no field for what the request lacks.
	var entry map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &entry), out.String())
	assert.ElementsMatch(t, []string{"time", "level", "msg", "method", "path", "status", "duration"}, slices.Collect(maps.Keys(entry)))
}
