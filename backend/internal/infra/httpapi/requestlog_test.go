package httpapi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRequestLog(t *testing.T) {
	var out bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&out, nil))

	router := New(logger, nil, Options{}).Handler()
	router.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/v0/health?token=secret", nil))

	var entry map[string]any
	require.NoError(t, json.Unmarshal(out.Bytes(), &entry), out.String())

	want := map[string]any{
		"level":  "INFO",
		"msg":    "request",
		"method": http.MethodGet,
		"path":   "/api/v0/health", // query strings may carry secrets
		"status": float64(http.StatusOK),
	}
	assert.Subset(t, entry, want)
	assert.Contains(t, entry, "duration")
	// No field may hold the query string, which may carry a secret, e.g.
	// the code in Google's sign-in callback.
	assert.NotContains(t, out.String(), "secret")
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
