package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecovery(t *testing.T) {
	var out bytes.Buffer
	a := New(slog.New(slog.NewJSONHandler(&out, nil)), nil, Options{})
	// The handler's own Content-Type must not label the error body.
	a.router.GET("/panic", func(ctx *gin.Context) {
		ctx.Header("Content-Type", "text/html")
		panic("secret detail")
	})

	response := httptest.NewRecorder()
	a.Handler().ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/panic", nil))

	require.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Equal(t, "application/problem+json", response.Header().Get("Content-Type"))

	// The client sees Huma's error shape, never the panic value.
	var problem map[string]any
	require.NoError(t, json.Unmarshal(response.Body.Bytes(), &problem))
	assert.InDelta(t, http.StatusInternalServerError, problem["status"], 0)
	assert.Equal(t, "/api/v0/problems/internal-error", problem["type"])
	assert.Equal(t, "Something went wrong on our side.", problem["detail"])
	assert.NotContains(t, response.Body.String(), "secret")

	// Expect the panic entry, then the request entry with status 500, which
	// says that the request panicked and leaves the value to the first.
	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 2)

	var panicked, request map[string]any
	require.NoError(t, json.Unmarshal([]byte(lines[0]), &panicked))
	require.NoError(t, json.Unmarshal([]byte(lines[1]), &request))

	assert.Equal(t, "panic", panicked["msg"])
	assert.Equal(t, "ERROR", panicked["level"])
	assert.Equal(t, "secret detail", panicked["value"])
	assert.NotEmpty(t, panicked["stack"])

	assert.Equal(t, "request", request["msg"])
	assert.InDelta(t, http.StatusInternalServerError, request["status"], 0)
	assert.Equal(t, "request panicked", request["err"])
}

// refusingWriter is a client whose connection takes no answer.
type refusingWriter struct{ *httptest.ResponseRecorder }

func (refusingWriter) Write([]byte) (int, error) { return 0, errors.New("write refused") }

// A failure whose answer cannot be written still has its request's line,
// which names that failure, after the line of the panic that the failed
// write became. No second problem takes its place.
func TestRecoveryFailedWrite(t *testing.T) {
	cases := map[string]struct {
		failure error
		status  int
		problem string
		err     string
	}{
		"a failure the handler chose": {
			failure: NewFailure(errors.New("upstream refused"), http.StatusServiceUnavailable, ProblemPrefix+"upstream-busy", "Upstream busy", "Try again shortly."),
			status:  http.StatusServiceUnavailable, problem: "upstream-busy", err: "upstream refused",
		},
		"an unexpected error": {
			failure: errors.New("disk full"),
			status:  http.StatusInternalServerError, problem: "internal-error", err: "disk full",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given an operation that fails, and a client that takes no answer.
			var out bytes.Buffer
			a := New(slog.New(slog.NewJSONHandler(&out, nil)), nil, Options{})
			huma.Register(a.Public(), huma.Operation{OperationID: "getFailing", Method: http.MethodGet, Path: "/failing"}, func(context.Context, *struct{}) (*struct{}, error) {
				return nil, c.failure
			})

			// When the client requests it.
			a.Handler().ServeHTTP(refusingWriter{httptest.NewRecorder()}, httptest.NewRequest(http.MethodGet, Prefix+"/failing", nil))

			// Then the two lines are the failed write's and the request's.
			lines := logLines(t, &out)
			require.Len(t, lines, 2)
			panicked, request := lines[0], lines[1]
			assert.Equal(t, "panic", panicked["msg"])
			assert.Contains(t, panicked["value"], "write refused")
			assert.Equal(t, "request", request["msg"])
			assert.InDelta(t, c.status, request["status"], 0)
			assert.Equal(t, c.problem, request["problem"])
			assert.Equal(t, c.err, request["err"])
		})
	}
}

// net/http uses [http.ErrAbortHandler] to abort a response on purpose.
func TestRecoveryAbort(t *testing.T) {
	a := New(discard, nil, Options{})
	a.router.GET("/abort", func(*gin.Context) { panic(http.ErrAbortHandler) })

	defer func() {
		v := recover()
		require.ErrorIs(t, asError(v), http.ErrAbortHandler, "recovered %v", v)
	}()

	a.Handler().ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/abort", nil))
	require.FailNow(t, "ErrAbortHandler must reach net/http")
}

func asError(v any) error {
	err, _ := v.(error)
	return err
}
