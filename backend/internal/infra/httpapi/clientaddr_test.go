package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// clientAddrInput calls [ClientAddr] from Resolve, as a feature's input
// does, beside an input Huma checks itself.
type clientAddrInput struct {
	Link string `query:"link" format:"uri"`
	addr netip.Addr
}

// Resolve fills the client address. Huma calls it before the handler.
func (in *clientAddrInput) Resolve(ctx huma.Context) []error {
	return ClientAddr(ctx, &in.addr)
}

// An operation that takes the client address is handed the request's,
// without a zone, and answers 500 before its handler when the request has
// none, logging why without telling the client.
func TestClientAddr(t *testing.T) {
	cases := []struct {
		name, remote  string
		query         string
		trusted       []string
		forwarded     string // the X-Forwarded-For header, unless empty
		status        int
		called        bool
		data, problem any
		detail        any
		causes        []any // the err of each log line that has one
	}{
		{
			name:   "a request with a client address reaches the handler with that address",
			remote: "192.0.2.10:1234", status: http.StatusOK,
			called: true, data: "192.0.2.10",
		},
		{
			name:   "a request from a peer with a zone reaches the handler with its address without the zone",
			remote: "[fe80::1%lo0]:1234", status: http.StatusOK,
			called: true, data: "fe80::1",
		},
		{
			name:   "a request from a trusted peer with a zone reaches the handler with the peer's address, the forwarded one ignored",
			remote: "[fe80::1%lo0]:1234", trusted: []string{"fe80::/10"}, forwarded: "198.51.100.7", status: http.StatusOK,
			called: true, data: "fe80::1",
		},
		{
			name:   "a request without a client address is answered 500 before the handler",
			remote: "invalid", status: http.StatusInternalServerError,
			problem: ProblemPrefix + "internal-error",
			detail:  "Something went wrong on our side.",
			causes:  []any{"Cannot determine the client address."},
		},
		{
			name:   "a request without a client address and with a refused input is logged without that input",
			remote: "invalid", query: "?link=hunter2%20%25zz", status: http.StatusInternalServerError,
			problem: ProblemPrefix + "internal-error",
			detail:  "Something went wrong on our side.",
			causes:  []any{"Cannot determine the client address."},
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			// Given
			var out bytes.Buffer
			a := New(slog.New(slog.NewJSONHandler(&out, nil)), nil, Options{})
			require.NoError(t, a.SetTrustedProxies(c.trusted))
			called := false
			huma.Register(a.Public(), huma.Operation{OperationID: "testClientAddr", Method: http.MethodGet, Path: "/test-client-addr"}, func(_ context.Context, in *clientAddrInput) (*Output[string], error) {
				called = true
				return Data(in.addr.String()), nil
			})
			request := httptest.NewRequest(http.MethodGet, Prefix+"/test-client-addr"+c.query, nil)
			request.RemoteAddr = c.remote
			if c.forwarded != "" {
				request.Header.Set("X-Forwarded-For", c.forwarded)
			}
			response := httptest.NewRecorder()

			// When
			a.Handler().ServeHTTP(response, request)

			// Then
			require.Equal(t, c.status, response.Code, response.Body.String())
			assert.Equal(t, c.called, called)
			body := decodeJSON(t, response.Body.Bytes())
			assert.Equal(t, c.data, body["data"])
			assert.Equal(t, c.problem, body["type"])
			assert.Equal(t, c.detail, body["detail"])
			assert.NotContains(t, response.Body.String(), "client address", "body leaks the cause")
			var causes []any
			for _, line := range logLines(t, &out) {
				if err, ok := line["err"]; ok {
					causes = append(causes, err)
				}
			}
			assert.Equal(t, c.causes, causes)
			assert.NotContains(t, out.String(), "hunter2", "log echoes input")
		})
	}
}
