package outbound

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"log"
	"log/slog"
	"math"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/logging"
	"amplop/internal/testkit/tlstest"
	"amplop/internal/util/microtime"
)

const (
	testTimeout  = 5 * time.Second // only ever fails a test: no server here is slow
	testMaxBytes = 1000
)

type dialFunc = func(ctx context.Context, network, address string) (net.Conn, error)

// serve starts an HTTPS server that answers with handler, after change, if
// any, has set it up. It returns a function that connects to it whatever
// address is dialed. The server's certificate names localhost.
func serve(t *testing.T, handler http.HandlerFunc, change func(*httptest.Server)) dialFunc {
	t.Helper()
	server := httptest.NewUnstartedServer(handler)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{tlstest.Certificate(t)}}
	server.Config.ErrorLog = log.New(io.Discard, "", 0) // a failed handshake is some tests' point
	if change != nil {
		change(server)
	}
	server.StartTLS()
	t.Cleanup(server.Close)
	return dialTo(server.Listener.Addr().String())
}

// dialTo returns a function that connects to server whatever address is
// dialed.
func dialTo(server string) dialFunc {
	return func(ctx context.Context, network, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, network, server)
	}
}

// answer is what a server answered, its body read to the end.
type answer struct {
	status int
	header http.Header
	body   string
}

// clientOver returns the client [NewPublicClient] makes, with dial opening
// its connections in place of the guard, which refuses a test's own server.
func clientOver(dial dialFunc, timeout time.Duration, maxBytes int64) *Client {
	client := NewPublicClient(slog.New(slog.DiscardHandler), timeout, maxBytes)
	client.dial = dial
	return client
}

// get sends a GET for url, with the headers given as names and values, and
// returns the answer, or the error of the request or of reading the body.
func get(t *testing.T, client *Client, url string, headers ...string) (answer, error) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, url, nil)
	require.NoError(t, err)
	for i := 0; i < len(headers); i += 2 {
		req.Header.Set(headers[i], headers[i+1])
	}
	response, err := client.Do(req)
	if err != nil {
		return answer{}, err
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	return answer{response.StatusCode, response.Header, string(body)}, err
}

// Every status is an answer, a redirect included, whose address is never
// asked.
func TestClientAnswers(t *testing.T) {
	for _, c := range []struct {
		name   string
		status int
	}{
		{"a success is an answer", http.StatusCreated},
		{"a redirect is an answer, not followed", http.StatusFound},
		{"a refusal is an answer", http.StatusGone},
		{"a server's failure is an answer", http.StatusServiceUnavailable},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a server whose first page answers with the status and
			// the address of another.
			var asked []string
			client := clientOver(serve(t, func(w http.ResponseWriter, r *http.Request) {
				asked = append(asked, r.URL.Path)
				if r.URL.Path == "/first" {
					w.Header().Set("Location", "https://localhost/elsewhere")
					w.WriteHeader(c.status)
				}
				_, _ = io.WriteString(w, "the answer")
			}, nil), testTimeout, testMaxBytes)

			// When it is asked.
			got, err := get(t, client, "https://localhost/first")

			// Then its answer comes back, from one request.
			require.NoError(t, err)
			assert.Equal(t, c.status, got.status)
			assert.Equal(t, "https://localhost/elsewhere", got.header.Get("Location"))
			assert.Equal(t, "the answer", got.body)
			assert.Equal(t, []string{"/first"}, asked)
		})
	}
}

// A request arrives with the headers its caller set.
func TestClientHeaders(t *testing.T) {
	// Given a server that notes a request's headers.
	var got http.Header
	client := clientOver(serve(t, func(_ http.ResponseWriter, r *http.Request) { got = r.Header }, nil), testTimeout, testMaxBytes)

	// When a request sets some, its own User-Agent among them.
	_, err := get(t, client, "https://localhost/", "Authorization", "vapid t=a,k=b", "Ttl", "60", "User-Agent", "a-caller")

	// Then they arrive unchanged.
	require.NoError(t, err)
	assert.Equal(t, "vapid t=a,k=b", got.Get("Authorization"))
	assert.Equal(t, "60", got.Get("Ttl"))
	assert.Equal(t, "a-caller", got.Get("User-Agent"))
}

// A cookie a server sets is not kept.
func TestClientNoCookies(t *testing.T) {
	// Given a server that sets a cookie with each answer.
	var cookies [][]*http.Cookie
	client := clientOver(serve(t, func(w http.ResponseWriter, r *http.Request) {
		cookies = append(cookies, r.Cookies())
		http.SetCookie(w, &http.Cookie{Name: "visitor", Value: "1", Path: "/"})
	}, nil), testTimeout, testMaxBytes)
	_, err := get(t, client, "https://localhost/")
	require.NoError(t, err)

	// When it is asked again.
	_, err = get(t, client, "https://localhost/")

	// Then it sees no cookie.
	require.NoError(t, err)
	require.Len(t, cookies, 2)
	assert.Empty(t, cookies[1])
}

// A server older than TLS 1.2 gets no request.
func TestClientTLSVersion(t *testing.T) {
	for _, c := range []struct {
		name    string
		version uint16 // the newest the server speaks
		want    error
	}{
		{"TLS 1.2 is enough", tls.VersionTLS12, nil},
		{"TLS 1.1 is refused", tls.VersionTLS11, errExchange},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			client := clientOver(serve(t, func(http.ResponseWriter, *http.Request) {}, func(server *httptest.Server) {
				server.TLS.MinVersion, server.TLS.MaxVersion = tls.VersionTLS10, c.version
			}), testTimeout, testMaxBytes)

			// When
			_, err := get(t, client, "https://localhost/")

			// Then
			assert.ErrorIs(t, err, c.want)
		})
	}
}

// A server that offers HTTP/2 too is spoken to over HTTP/1.1, which the
// client names in the handshake.
func TestClientProtocol(t *testing.T) {
	// Given such a server.
	var spoken, negotiated string
	client := clientOver(serve(t, func(_ http.ResponseWriter, r *http.Request) {
		spoken, negotiated = r.Proto, r.TLS.NegotiatedProtocol
	}, func(server *httptest.Server) {
		server.EnableHTTP2 = true
		server.TLS.NextProtos = []string{"h2", "http/1.1"} // httptest names h2 alone
	}), testTimeout, testMaxBytes)

	// When it is asked.
	_, err := get(t, client, "https://localhost/")

	// Then it saw HTTP/1.1.
	require.NoError(t, err)
	assert.Equal(t, "HTTP/1.1", spoken)
	assert.Equal(t, "http/1.1", negotiated)
}

// Each request opens a connection of its own.
func TestClientNewConnections(t *testing.T) {
	// Given a client whose first answer was read to its end, when net/http
	// could keep the connection.
	var from []string
	client := clientOver(serve(t, func(w http.ResponseWriter, r *http.Request) {
		from = append(from, r.RemoteAddr)
		_, _ = io.WriteString(w, "the answer")
	}, nil), testTimeout, testMaxBytes)
	_, err := get(t, client, "https://localhost/")
	require.NoError(t, err)

	// When it asks again.
	_, err = get(t, client, "https://localhost/")

	// Then the server saw two connections.
	require.NoError(t, err)
	require.Len(t, from, 2)
	assert.NotEqual(t, from[0], from[1])
}

// A request is sent once: net/http would send a GET again whose kept
// connection was dropped.
func TestClientSentOnce(t *testing.T) {
	// Given a server that answered one request, and drops the connection of
	// every later one.
	var asked atomic.Int64
	client := clientOver(serve(t, func(http.ResponseWriter, *http.Request) {
		if asked.Add(1) > 1 {
			panic(http.ErrAbortHandler)
		}
	}, nil), testTimeout, testMaxBytes)
	_, err := get(t, client, "https://localhost/")
	require.NoError(t, err)

	// When a GET is sent.
	_, err = get(t, client, "https://localhost/")

	// Then it failed, and the server saw it once.
	require.ErrorIs(t, err, errExchange)
	assert.Equal(t, int64(2), asked.Load())
}

// serveRaw starts a server that writes text as it is, whatever is asked,
// then waits for the client to leave. It returns a function that connects to
// it, and what the wait ended with: [io.EOF] once the client closed the
// connection.
func serveRaw(t *testing.T, text string) (dialFunc, <-chan error) {
	t.Helper()
	left := make(chan error, 1)
	return serve(t, func(w http.ResponseWriter, _ *http.Request) {
		conn, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			left <- err
			return
		}
		defer conn.Close()
		_, _ = io.WriteString(conn, text)
		_ = conn.SetReadDeadline(microtime.Now().Add(testTimeout))
		_, err = conn.Read(make([]byte, 1))
		left <- err
	}, nil), left
}

// A connection closes with its answer, though the server would keep it.
func TestClientConnectionClosed(t *testing.T) {
	for _, c := range []struct {
		name string
		read bool // the answer's body, before it is closed
	}{
		{"an answer read to its end", true},
		{"an answer closed unread", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given an answer, and a client whose timeout is over only after
			// the server stopped waiting.
			dial, left := serveRaw(t, "HTTP/1.1 200 OK\r\nContent-Length: 10\r\n\r\nthe answer")
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost/", nil)
			require.NoError(t, err)
			response, err := clientOver(dial, 2*testTimeout, testMaxBytes).Do(req)
			require.NoError(t, err)
			if c.read {
				_, err = io.ReadAll(response.Body)
				require.NoError(t, err)
			}

			// When its body is closed.
			err = response.Body.Close()

			// Then the client left.
			require.NoError(t, err)
			assert.ErrorIs(t, <-left, io.EOF)
		})
	}
}

// The environment's proxy is not used: through one, the guard would see the
// proxy's address and not the server's.
func TestClientProxyIgnored(t *testing.T) {
	// Given a proxy in the environment, which Go's own client uses for the
	// address, and a client that notes what it dials.
	const url = "https://mail.example.com/"
	proxy, err := http.ProxyFromEnvironment(httptest.NewRequest(http.MethodGet, url, nil))
	require.NoError(t, err)
	require.NotNil(t, proxy, "TestMain sets a proxy")
	require.Equal(t, proxyAddress, proxy.Host)
	var dialed string
	client := clientOver(func(_ context.Context, _, address string) (net.Conn, error) {
		dialed = address
		return nil, errors.New("no connection in this test")
	}, testTimeout, testMaxBytes)

	// When a request is sent.
	_, err = get(t, client, url)

	// Then the server itself was dialed.
	require.Error(t, err)
	assert.Equal(t, "mail.example.com:443", dialed)
}

// closeRecorder is a request's body that notes its close.
type closeRecorder struct {
	io.Reader
	closed bool
}

func (r *closeRecorder) Close() error {
	r.closed = true
	return nil
}

// A URL the client does not take is refused before anything is dialed, and
// the request's body is closed, as net/http does.
func TestClientURLRefused(t *testing.T) {
	for _, c := range []struct {
		name string
		url  string
		want error
	}{
		{"plain HTTP is refused", "http://localhost/", errNotHTTPS},
		{"a user name is refused", "https://kate@localhost/", errUserInfo},
		{"a user name and a password are refused", "https://kate:secret@localhost/", errUserInfo},
		{"an IPv6 zone is refused", "https://[::1%25a-name]/", errZone},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a request with a body.
			client := clientOver(func(context.Context, string, string) (net.Conn, error) {
				assert.Fail(t, "a connection was opened")
				return nil, net.ErrClosed
			}, testTimeout, testMaxBytes)
			body := &closeRecorder{Reader: strings.NewReader("a body")}
			req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, c.url, body)
			require.NoError(t, err)

			// When it is sent.
			_, err = client.Do(req) //nolint:bodyclose // A refused request has no answer.

			// Then it is refused, and its body closed.
			require.ErrorIs(t, err, c.want)
			assert.True(t, body.closed)
		})
	}

	t.Run("a request without a body is refused too", func(t *testing.T) {
		// Given
		client := clientOver(nil, testTimeout, testMaxBytes)

		// When
		_, err := get(t, client, "http://localhost/")

		// Then
		assert.ErrorIs(t, err, errNotHTTPS)
	})
}

// zipped returns text compressed with gzip.
func zipped(t *testing.T, text string) string {
	t.Helper()
	var out bytes.Buffer
	writer := gzip.NewWriter(&out)
	_, err := io.WriteString(writer, text)
	require.NoError(t, err)
	require.NoError(t, writer.Close())
	return out.String()
}

// An answer's body is read up to the client's size and no further, counted
// as the caller gets it.
func TestClientBodyCap(t *testing.T) {
	atCap, pastCap := strings.Repeat("a", testMaxBytes), strings.Repeat("a", 3*testMaxBytes)
	for _, c := range []struct {
		name     string
		maxBytes int64
		zipped   bool     // the server compresses its answer
		headers  []string // the request's, as names and values
		answer   string
		want     string
		wantErr  error
	}{
		{"a body of the size is read whole", testMaxBytes, false, nil, atCap, atCap, nil},
		{"a longer body stops at the size", testMaxBytes, false, nil, pastCap, atCap, errAnswerTooLarge},
		{"a compressed body is counted once decompressed", testMaxBytes, true, nil, zipped(t, pastCap), atCap, errAnswerTooLarge},
		{"a body the caller asked compressed is counted as sent", testMaxBytes, true, []string{"Accept-Encoding", "gzip"}, zipped(t, pastCap), zipped(t, pastCap), nil},
		{"the largest size there is reads a body whole", math.MaxInt64, false, nil, pastCap, pastCap, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a server's answer.
			client := clientOver(serve(t, func(w http.ResponseWriter, _ *http.Request) {
				if c.zipped {
					w.Header().Set("Content-Encoding", "gzip")
				}
				_, _ = io.WriteString(w, c.answer)
			}, nil), testTimeout, c.maxBytes)

			// When its body is read.
			got, err := get(t, client, "https://localhost/", c.headers...)

			// Then it holds at most the size.
			require.ErrorIs(t, err, c.wantErr)
			assert.Equal(t, c.want, got.body)
		})
	}
}

// A body that ended stays ended, however often it is read.
func TestClientBodyEnd(t *testing.T) {
	for _, c := range []struct {
		name string
		size int // the answer's
		want error
	}{
		{"a body read whole stays at its end", testMaxBytes, io.EOF},
		{"a body past the size stays too large", 3 * testMaxBytes, errAnswerTooLarge},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given an answer whose body was read until it ended.
			client := clientOver(serve(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _ = io.WriteString(w, strings.Repeat("a", c.size))
			}, nil), testTimeout, testMaxBytes)
			req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "https://localhost/", nil)
			require.NoError(t, err)
			response, err := client.Do(req)
			require.NoError(t, err)
			defer response.Body.Close()
			_, _ = io.ReadAll(response.Body)

			// When it is read again.
			n, err := response.Body.Read(make([]byte, 10))

			// Then it is still at that end.
			assert.Zero(t, n)
			assert.ErrorIs(t, err, c.want)
		})
	}
}

// An answer that switches protocols, whose connection the request's context
// would not end, is refused and that connection closed.
func TestClientSwitchedProtocols(t *testing.T) {
	// Given a server that switches unasked.
	dial, left := serveRaw(t, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: other\r\n\r\n")

	// When it is asked.
	_, err := get(t, clientOver(dial, 2*testTimeout, testMaxBytes), "https://localhost/")

	// Then there is no answer, and the client left.
	require.ErrorIs(t, err, errExchange)
	assert.ErrorIs(t, <-left, io.EOF)
}

// An answer's header has a size of its own, far below Go's 10 MB.
func TestClientHeaderCap(t *testing.T) {
	// Given a server whose header is twice the size.
	client := clientOver(serve(t, func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("X-Long", strings.Repeat("a", 2*http.DefaultMaxHeaderBytes))
	}, nil), testTimeout, testMaxBytes)

	// When it is asked.
	_, err := get(t, client, "https://localhost/")

	// Then there is no answer.
	assert.ErrorIs(t, err, errExchange)
}

// No failure's error holds the host's name or address, the path, the query, or
// what the server sent, and each is of the kind [Client.Do] and [redact] promise.
func TestClientErrors(t *testing.T) {
	// The server's certificate names localhost, so a request for another
	// name fails at the certificate.
	const (
		path     = "/secret-path?token=secret-query"
		trusted  = "https://localhost" + path
		unknown  = "https://secret-host.example" + path
		sent     = "secret-answer" // what a server sends
		leftFrom = "secret-cause"  // what a context was cancelled with
	)
	over := func(dial dialFunc) *Client { return clientOver(dial, testTimeout, testMaxBytes) }
	guarded := func(t *testing.T) *Client { // whose DNS server knows no name
		resolveNames(t, nil)
		return NewPublicClient(slog.New(slog.DiscardHandler), testTimeout, testMaxBytes)
	}
	ok := func(http.ResponseWriter, *http.Request) {}
	half := func(w http.ResponseWriter) {
		w.Header().Set("Content-Length", "100")
		_, _ = io.WriteString(w, sent)
		w.(http.Flusher).Flush()
	}

	for _, c := range []struct {
		name string
		url  string
		// client returns a client for the row's server, which may end the
		// request by cancel.
		client       func(t *testing.T, cancel context.CancelCauseFunc) *Client
		want         error
		cancelInBody bool // cancel once the answer's body began
	}{
		{"a name that does not exist fails at the lookup", unknown, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return guarded(t)
		}, errLookup, false},
		{"a port out of range fails the exchange", "https://secret-host.example:99999" + path, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return guarded(t)
		}, errExchange, false},
		{"a refused connection keeps the system's reason", trusted, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return over(dialTo("127.0.0.1:" + closedPort(t)))
		}, syscall.ECONNREFUSED, false},
		{"a refused address is ErrRefused", "https://127.0.0.1:1" + path, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return guarded(t)
		}, ErrRefused, false},
		{"a certificate for another name is not trusted", unknown, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return over(serve(t, ok, nil))
		}, errCertificate, false},
		{"a certificate of an unknown authority is not trusted", trusted, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			// Without one of its own, httptest's server presents its own.
			return over(serve(t, ok, func(server *httptest.Server) { server.TLS = nil }))
		}, errCertificate, false},
		{"a redirect that cannot be read fails the exchange", trusted, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return over(serve(t, func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Location", "https://["+sent)
				w.WriteHeader(http.StatusFound)
			}, nil))
		}, errExchange, false},
		{"a body cut short fails the exchange", trusted, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return over(serve(t, func(w http.ResponseWriter, _ *http.Request) {
				half(w)
				panic(http.ErrAbortHandler)
			}, nil))
		}, errExchange, false},
		// net/http returns the cause, and DBOS gives one to the context it
		// cancels.
		{"a request cancelled before its answer says so, not why", trusted, func(t *testing.T, cancel context.CancelCauseFunc) *Client {
			return over(serve(t, func(_ http.ResponseWriter, r *http.Request) {
				cancel(errors.New(leftFrom))
				<-r.Context().Done()
			}, nil))
		}, context.Canceled, false},
		{"a request cancelled in its answer's body says so, not why", trusted, func(t *testing.T, _ context.CancelCauseFunc) *Client {
			return over(serve(t, func(w http.ResponseWriter, r *http.Request) {
				half(w)
				<-r.Context().Done()
			}, nil))
		}, context.Canceled, true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a request that will fail.
			ctx, cancel := context.WithCancelCause(t.Context())
			defer cancel(nil)
			client := c.client(t, cancel)
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.url, nil)
			require.NoError(t, err)

			// When it is sent and its answer read.
			response, err := client.Do(req)
			if err == nil {
				defer response.Body.Close()
				if c.cancelInBody {
					cancel(errors.New(leftFrom))
				}
				_, err = io.ReadAll(response.Body)
			}

			// Then the error has its kind, and nothing of the address or the
			// server.
			require.ErrorIs(t, err, c.want)
			assert.NotContains(t, err.Error(), "secret")
			assert.NotContains(t, err.Error(), "localhost")
			assert.NotContains(t, err.Error(), "127.0.0.1")
		})
	}
}

// pipeListener is a server's listener inside a synctest bubble: a server
// accepts the far end of each pipe that dial makes.
type pipeListener struct {
	accepted chan net.Conn
	closed   chan struct{}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	select {
	case conn := <-l.accepted:
		return conn, nil
	case <-l.closed:
		return nil, net.ErrClosed
	}
}

func (l *pipeListener) Close() error {
	close(l.closed)
	return nil
}

func (l *pipeListener) Addr() net.Addr { return &net.TCPAddr{} }

func (l *pipeListener) dial(context.Context, string, string) (net.Conn, error) {
	near, far := net.Pipe()
	l.accepted <- far
	return near, nil
}

// inBubble runs test in a synctest bubble, whose clock is fake, so nothing
// waits. test gets a function that connects to an HTTPS server that answers
// with handler.
func inBubble(t *testing.T, handler http.HandlerFunc, test func(t *testing.T, dial dialFunc)) {
	t.Helper()
	config := &tls.Config{Certificates: []tls.Certificate{tlstest.Certificate(t)}}
	present := microtime.Now()
	synctest.Test(t, func(t *testing.T) {
		// A bubble starts in 2000; the certificate is valid at present.
		time.Sleep(time.Until(present))
		server := &http.Server{TLSConfig: config, Handler: handler}
		listener := &pipeListener{accepted: make(chan net.Conn), closed: make(chan struct{})}
		go func() { _ = server.ServeTLS(listener, "", "") }()
		defer server.Close()
		test(t, listener.dial)
		// A pipe holds nothing, so the closing messages of its two ends can
		// wait for each other until a deadline. The bubble's clock stops when
		// the test ends, so they get their time here.
		time.Sleep(time.Minute)
	})
}

// A client's timeout ends an exchange wherever it waits, the answer's body
// included, and a caller's own deadline ends it earlier.
func TestClientTimeout(t *testing.T) {
	const timeout = 30 * time.Second
	for _, c := range []struct {
		name     string
		noDial   bool          // no connection is made in time
		half     bool          // the server sends half its answer's body
		deadline time.Duration // the caller's; zero: none
		want     time.Duration
	}{
		{"a connection that takes too long", true, false, 0, timeout},
		{"a server that never answers", false, false, 0, timeout},
		{"an answer that stops halfway", false, true, 0, timeout},
		{"a caller with less time", false, true, 5 * time.Second, 5 * time.Second},
	} {
		t.Run(c.name, func(t *testing.T) {
			inBubble(t, func(w http.ResponseWriter, r *http.Request) {
				if c.half {
					w.Header().Set("Content-Length", "100")
					_, _ = w.Write(make([]byte, 50))
					w.(http.Flusher).Flush()
				}
				<-r.Context().Done()
			}, func(t *testing.T, dial dialFunc) {
				// Given a server that goes silent, or is never reached.
				if c.noDial {
					dial = func(context.Context, string, string) (net.Conn, error) {
						time.Sleep(2 * timeout)
						return nil, net.ErrClosed
					}
				}
				client := clientOver(dial, timeout, testMaxBytes)
				ctx := t.Context()
				if c.deadline != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, c.deadline)
					defer cancel()
				}
				start := microtime.Now()

				// When a request is sent and its answer read.
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://localhost/", nil)
				require.NoError(t, err)
				response, err := client.Do(req)
				if c.half {
					require.NoError(t, err)
					defer response.Body.Close()
					_, err = io.ReadAll(response.Body)
				}

				// Then it ended on time, and says so.
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.Equal(t, c.want, time.Since(start))
			})
		})
	}
}

// An exchange ends by the client's timeout also when the server has stopped
// reading, though closing a connection first waits to write to it.
func TestClientServerNotReading(t *testing.T) {
	for _, c := range []struct {
		name     string
		deadline time.Duration // the caller's; zero: none
	}{
		{"a caller without a deadline waits for the timeout", 0},
		{"a caller with less time waits for the timeout at most", testTimeout / 5},
	} {
		t.Run(c.name, func(t *testing.T) {
			inBubble(t, func(w http.ResponseWriter, _ *http.Request) {
				_, _, _ = w.(http.Hijacker).Hijack() // nothing reads or answers after this
			}, func(t *testing.T, dial dialFunc) {
				// Given a server that takes the request and reads no more.
				client := clientOver(dial, testTimeout, testMaxBytes)
				ctx := t.Context()
				if c.deadline != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, c.deadline)
					defer cancel()
				}
				req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://localhost/", nil)
				require.NoError(t, err)
				start := microtime.Now()

				// When a request is sent.
				_, err = client.Do(req) //nolint:bodyclose // A failed request has no answer.

				// Then it ended by the timeout.
				require.ErrorIs(t, err, context.DeadlineExceeded)
				assert.LessOrEqual(t, time.Since(start), testTimeout)
			})
		})
	}
}

// A handshake whose request gave up ends too, after the client's timeout,
// since net/http goes on with it.
func TestClientHandshakeTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a server that is slow to take a connection and never speaks,
		// and a request with less time than the client.
		start := microtime.Now()
		closed := make(chan time.Duration, 1)
		client := clientOver(func(context.Context, string, string) (net.Conn, error) {
			time.Sleep(testTimeout / 4)
			near, far := net.Pipe()
			go func() {
				_, _ = io.Copy(io.Discard, far)
				closed <- time.Since(start)
			}()
			return near, nil
		}, testTimeout, testMaxBytes)
		ctx, cancel := context.WithTimeout(t.Context(), testTimeout/2)
		defer cancel()
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://localhost/", nil)
		require.NoError(t, err)

		// When the request gives up.
		_, err = client.Do(req) //nolint:bodyclose // A failed request has no answer.

		// Then its connection closes once the client's timeout is over,
		// counted from the start of the dial.
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, testTimeout, <-closed)
	})
}

// noDeadlineConn is a connection that takes no deadline, and notes its close.
type noDeadlineConn struct {
	net.Conn
	closed bool
}

func (c *noDeadlineConn) SetDeadline(time.Time) error { return errors.New("no deadline") }

func (c *noDeadlineConn) Close() error {
	c.closed = true
	return nil
}

// A connection that takes no deadline is not used.
func TestClientDeadlineNotSet(t *testing.T) {
	// Given a client whose connection is such a one.
	conn := &noDeadlineConn{}
	client := clientOver(func(context.Context, string, string) (net.Conn, error) { return conn, nil }, testTimeout, testMaxBytes)

	// When a request is sent.
	_, err := get(t, client, "https://localhost/")

	// Then it fails, and the connection is closed.
	require.ErrorIs(t, err, errExchange)
	assert.True(t, conn.closed)
}

// writeDeadlineConn is a connection that notes its write deadline.
type writeDeadlineConn struct {
	net.Conn
	set time.Time
}

func (c *writeDeadlineConn) SetWriteDeadline(t time.Time) error {
	c.set = t
	return nil
}

// A write deadline moves the end of a client's connection only to earlier.
func TestEndingConnWriteDeadline(t *testing.T) {
	end := time.Date(2026, 12, 27, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name      string
		set, want time.Time
	}{
		{"an earlier one is kept", end.Add(-time.Second), end.Add(-time.Second)},
		{"a later one is the end", end.Add(time.Second), end},
		{"none is the end", time.Time{}, end},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			inner := &writeDeadlineConn{}
			conn := &endingConn{Conn: inner, end: end}

			// When
			err := conn.SetWriteDeadline(c.set)

			// Then
			require.NoError(t, err)
			assert.Equal(t, c.want, inner.set)
		})
	}
}

// A dial of the public client ends within the client's timeout even when its
// request gave up, since net/http goes on with a dial it began: here one
// whose name lookup never ends.
func TestPublicDialTimeout(t *testing.T) {
	inBubbleWithoutDNS(t, func(t *testing.T) {
		// Given a client with less time for each connection than a lookup
		// waits by itself.
		client := NewPublicClient(slog.New(slog.DiscardHandler), lookupLimit, testMaxBytes)
		start := microtime.Now()

		// When its transport dials for a request that is gone.
		_, err := client.http.Transport.(*http.Transport).DialContext(t.Context(), "tcp", "mail.example.com:443")

		// Then the dial ended on time.
		require.Error(t, err)
		assert.Equal(t, lookupLimit, time.Since(start))
	})
}

// A client nobody set up sends nothing: it has no guard and no limits.
func TestClientZero(t *testing.T) {
	// Given a server the test program trusts, and a client made without
	// NewPublicClient.
	var asked bool
	var url string
	serve(t, func(http.ResponseWriter, *http.Request) { asked = true }, func(server *httptest.Server) {
		url = "https://" + server.Listener.Addr().String()
	})
	client := new(Client)

	// When it sends a request.
	send := func() { _, _ = get(t, client, url) }

	// Then it panics, and the server saw none.
	assert.Panics(t, send)
	assert.False(t, asked)
}

// The public client reaches neither this machine nor a metadata service, and
// logs the refusal with the ID of the request it was sent for.
func TestNewPublicClientAddressRefused(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "169.254.169.254"} {
		t.Run(host, func(t *testing.T) {
			// Given
			var log bytes.Buffer
			client := NewPublicClient(logging.New(&log), testTimeout, testMaxBytes)
			ctx := logging.WithRequestID(t.Context(), "a-request")
			req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://"+host+":1/", nil)
			require.NoError(t, err)

			// When
			_, err = client.Do(req) //nolint:bodyclose // A refused request has no answer.

			// Then
			require.ErrorIs(t, err, ErrRefused)
			assert.Contains(t, log.String(), "addr="+host+":1 rule=public request_id=a-request\n")
		})
	}
}

// A client without a limit cannot be made: a zero timeout would mean none.
func TestNewPublicClientLimits(t *testing.T) {
	for _, c := range []struct {
		name     string
		timeout  time.Duration
		maxBytes int64
	}{
		{"no timeout", 0, testMaxBytes},
		{"a negative timeout", -time.Second, testMaxBytes},
		{"no size", testTimeout, 0},
		{"a negative size", testTimeout, -1},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			logger := slog.New(slog.DiscardHandler)

			// When
			construct := func() { NewPublicClient(logger, c.timeout, c.maxBytes) }

			// Then
			assert.Panics(t, construct)
		})
	}
}
