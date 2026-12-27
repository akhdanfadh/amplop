package server

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/hashicorp/go-gatedio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
)

// A client whose connection breaks is named by no log line, whether it
// broke while the client sent its request or while it took its answer.
func TestListenBrokenConnection(t *testing.T) {
	cases := map[string]struct {
		request string
		// reply is the start of what the server sends once it is busy with
		// the part of the exchange that the client then breaks.
		reply  string
		logged string
	}{
		// The server asks for the body once it starts to read it (RFC 9110,
		// section 10.1.1).
		"while sending": {
			request: "POST /api/v0/test/notes HTTP/1.1\r\nHost: x\r\nOrigin: http://x\r\nContent-Type: application/json\r\nContent-Length: 1000\r\nExpect: 100-continue\r\n\r\n",
			reply:   "HTTP/1.1 100 Continue\r\n", logged: ` problem=internal-error err="read tcp: `,
		},
		"while reading a large answer": {
			request: "GET /api/v0/test/notes HTTP/1.1\r\nHost: x\r\n\r\n",
			reply:   "HTTP/1.1 200 OK\r\n", logged: "write tcp: ",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a server with an operation that takes a body, and one
			// whose answer is larger than the socket's buffers and starts
			// once the request's time has run out: only then does Huma panic
			// with a failed write's error.
			logs := gatedio.NewByteBuffer()
			logger := slog.New(slog.NewTextHandler(logs, nil))
			api := httpapi.New(logger, nil, httpapi.Options{RequestTimeout: 10 * time.Millisecond})
			huma.Register(api.Public(), huma.Operation{OperationID: "createTestNote", Method: http.MethodPost, Path: "/test/notes"},
				func(context.Context, *struct{ Body struct{ Note string } }) (*struct{}, error) { return nil, nil })
			huma.Register(api.Public(), huma.Operation{OperationID: "listTestNotes", Method: http.MethodGet, Path: "/test/notes"},
				func(ctx context.Context, _ *struct{}) (*struct{ Body []string }, error) {
					<-ctx.Done()
					return &struct{ Body []string }{[]string{strings.Repeat("n", 40<<20)}}, nil
				})
			listener := newListener(t)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- listen(ctx, listener, api.Handler(), logger) }()
			// And a client whose request it is busy with.
			conn, err := net.Dial("tcp", listener.Addr().String())
			require.NoError(t, err)
			_, err = conn.Write([]byte(c.request))
			require.NoError(t, err)
			reply, err := bufio.NewReader(conn).ReadString('\n')
			require.NoError(t, err)
			require.Equal(t, c.reply, reply)

			// When the client resets the connection.
			require.NoError(t, conn.(*net.TCPConn).SetLinger(0))
			require.NoError(t, conn.Close())
			cancel()
			require.NoError(t, <-done, "the server did not end the request")

			// Then the log says what broke, and not whose connection.
			assert.Contains(t, logs.String(), c.logged)
			assert.NotContains(t, logs.String(), conn.LocalAddr().String())
		})
	}
}

// A client that stops sending its request's body is answered 408 once the
// time to read it is over, so the connection's timeout still counts as one.
func TestListenStalledBody(t *testing.T) {
	// Given a server with an operation that waits a short time for its body.
	api := httpapi.New(discard, nil, httpapi.Options{})
	huma.Register(api.Public(), huma.Operation{OperationID: "createTestNote", Method: http.MethodPost, Path: "/test/notes", BodyReadTimeout: 5 * time.Millisecond},
		func(context.Context, *struct{ Body struct{ Note string } }) (*struct{}, error) { return nil, nil })
	listener := newListener(t)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- listen(ctx, listener, api.Handler(), discard) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})
	conn, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })

	// When a client sends the request's headers and no body.
	_, err = conn.Write([]byte("POST /api/v0/test/notes HTTP/1.1\r\nHost: x\r\nOrigin: http://x\r\nContent-Type: application/json\r\nContent-Length: 1000\r\n\r\n"))
	require.NoError(t, err)
	answer, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	t.Cleanup(func() { answer.Body.Close() })

	// Then the answer says that the request took too long, not that the
	// server failed.
	assert.Equal(t, http.StatusRequestTimeout, answer.StatusCode)
}

// A request whose body cannot be read leaves none of it in the log. A body cut
// off still says so.
func TestListenUnreadableBody(t *testing.T) {
	cases := map[string]struct{ rest, logged string }{
		"malformed": {
			rest:   "Transfer-Encoding: chunked\r\n\r\n0\r\nhunter2\r\n\r\n",
			logged: ` problem=internal-error err="request body cannot be read"`,
		},
		"cut off": {
			rest:   "Content-Length: 1000\r\n\r\nhunter2",
			logged: ` problem=internal-error err="unexpected EOF"`,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a server with an operation that takes a body, and a
			// client connected to it.
			logs := gatedio.NewByteBuffer()
			logger := slog.New(slog.NewTextHandler(logs, nil))
			api := httpapi.New(logger, nil, httpapi.Options{})
			huma.Register(api.Public(), huma.Operation{OperationID: "createTestNote", Method: http.MethodPost, Path: "/test/notes"},
				func(context.Context, *struct{ Body struct{ Note string } }) (*struct{}, error) { return nil, nil })
			listener := newListener(t)
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan error, 1)
			go func() { done <- listen(ctx, listener, api.Handler(), logger) }()
			conn, err := net.Dial("tcp", listener.Addr().String())
			require.NoError(t, err)
			t.Cleanup(func() { conn.Close() })

			// When the client sends such a body, and then ends its side.
			_, err = conn.Write([]byte("POST /api/v0/test/notes HTTP/1.1\r\nHost: x\r\nOrigin: http://x\r\nContent-Type: application/json\r\n" + c.rest))
			require.NoError(t, err)
			require.NoError(t, conn.(*net.TCPConn).CloseWrite())
			answer, err := http.ReadResponse(bufio.NewReader(conn), nil)
			require.NoError(t, err)
			require.NoError(t, answer.Body.Close())
			cancel()
			require.NoError(t, <-done, "the server did not end the request")

			// Then the log says that the read failed, and not what was sent.
			assert.Contains(t, logs.String(), c.logged)
			assert.NotContains(t, logs.String(), "hunter2")
		})
	}
}

// A connection's failed ReadFrom, which net/http sends a file with, names no
// client either. No log line holds its error today, so this test reads it
// from the connection.
func TestNamelessConnReadFrom(t *testing.T) {
	// Given a connection that is closed for writing.
	listener := namelessListener{newListener(t)}
	client, err := net.Dial("tcp", listener.Addr().String())
	require.NoError(t, err)
	t.Cleanup(func() { client.Close() })
	conn, err := listener.Accept()
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close() })
	require.NoError(t, conn.(*namelessConn).CloseWrite())

	// When it is sent a text.
	_, err = conn.(io.ReaderFrom).ReadFrom(strings.NewReader("note"))

	// Then the error says what failed, and neither end's address.
	var broken *net.OpError
	require.ErrorAs(t, err, &broken)
	assert.Contains(t, err.Error(), "readfrom tcp: write tcp: ")
	assert.NotContains(t, err.Error(), client.LocalAddr().String())
}
