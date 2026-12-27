package outbound

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"amplop/internal/util/microtime"
)

// The client's own refusals, of a URL or of an answer's size.
var (
	errNotHTTPS       = errors.New("the address is not https")
	errUserInfo       = errors.New("the address holds a user name or password")
	errZone           = errors.New("the address holds a zone")
	errAnswerTooLarge = errors.New("the answer is too large")
)

// What stands in for a failure whose own text may name the address or quote
// the server.
var (
	errLookup      = errors.New("the name lookup failed")
	errCertificate = errors.New("the server's certificate is not trusted")
	errExchange    = errors.New("the exchange failed") // also an answer that switches protocols
)

// Client sends requests to addresses a member's client or a stranger chose.
// Only [NewPublicClient] makes one that sends: any other panics at its first
// request, before it connects. It is safe for concurrent use.
type Client struct {
	// A pointer, since an http.Client nobody set up sends with no guard.
	http *http.Client
	// The guard's; a field so that a test can reach its own server.
	dial     func(ctx context.Context, network, address string) (net.Conn, error)
	maxBytes int64
}

// NewPublicClient returns a [Client] that reaches public addresses alone,
// over HTTPS, and logs each address it refuses to logger. It ignores the
// environment's proxy settings.
//
// timeout bounds a whole exchange, from connecting to the end of the
// answer's body; a request's context can end it earlier, unless the server
// has stopped reading. maxBytes bounds the body, counted after decompression;
// a request that sets its own Accept-Encoding gets the body as sent, and
// maxBytes counts that. It panics unless both are above zero.
//
// Each request opens a connection of its own, over HTTP/1.1, which closes
// with its answer, or when timeout is over.
//
// DESIGN: the server is a stranger's, so nothing it does may outlive timeout,
// send a request twice, or reach another request.
func NewPublicClient(logger *slog.Logger, timeout time.Duration, maxBytes int64) *Client {
	// A zero timeout would mean none.
	if timeout <= 0 || maxBytes <= 0 {
		panic("outbound: a client needs a timeout and a size above zero")
	}
	// The dial has the timeout too: a transport goes on with a dial after its
	// request gave up.
	guarded := guard{rule: publicRule, logger: logger, dialer: net.Dialer{Timeout: timeout}}

	client := &Client{dial: guarded.dial, maxBytes: maxBytes}
	var protocols http.Protocols
	protocols.SetHTTP1(true)
	transport := &http.Transport{
		// Through a proxy the check would see the proxy's address.
		Proxy: nil,
		DialContext: func(ctx context.Context, network, address string) (net.Conn, error) {
			end := microtime.Now().Add(timeout)
			conn, err := client.dial(ctx, network, address)
			if err != nil {
				return nil, err
			}
			if err := conn.SetDeadline(end); err != nil {
				conn.Close() //nolint:errcheck // Nothing was sent, so nothing is lost.
				return nil, err
			}
			return &endingConn{Conn: conn, end: end}, nil
		},
		// HTTP/1.1 alone, also Go's default beside a DialContext, and a
		// connection for each request. Otherwise net/http can send a request
		// again by itself, and over HTTP/2 a server that answers each connection
		// with GOAWAY makes it do so without a count or a pause. A kept
		// connection its server closes also fails the POST sent on it at that
		// moment.
		Protocols:         &protocols,
		DisableKeepAlives: true,
		// The protocol is named, since Apple's push service asks a sender to
		// choose it in the TLS handshake
		// (https://developer.apple.com/documentation/usernotifications/sending-web-push-notifications-in-web-apps-and-browsers).
		TLSClientConfig:        &tls.Config{MinVersion: tls.VersionTLS12, NextProtos: []string{"http/1.1"}},
		MaxResponseHeaderBytes: http.DefaultMaxHeaderBytes, // as much as Go's server takes; Go's default for an answer is 10 times that
	}

	client.http = &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Timeout: timeout,
	}
	return client
}

// endingConn is a connection whose SetWriteDeadline never goes past end.
//
// NOTE: closing a connection over TLS first waits to write to it, with a
// limit of its own (seen with Go 1.27.5, https://go.dev/issue/45162).
type endingConn struct {
	net.Conn
	end time.Time
}

// SetWriteDeadline sets t, or end when t is later or none.
func (c *endingConn) SetWriteDeadline(t time.Time) error {
	if t.IsZero() || t.After(c.end) {
		t = c.end
	}
	return c.Conn.SetWriteDeadline(t)
}

// Do sends req, leaving its headers alone, and returns the answer, whose body
// the caller closes. Any status but 101 (Switching Protocols) is an answer,
// and a redirect is one too, not followed, unless its Location cannot be
// read. It sends and keeps no cookies of its own. It refuses a URL that is
// not https or holds a user name, a password, or an IPv6 zone; the port is
// the caller's to check.
//
// When the first address of a name is refused and the others fail before the
// time is up, the error wraps [ErrRefused]. Time running out, the whole
// exchange's or one step's, is [context.DeadlineExceeded], and a cancelled
// request [context.Canceled].
//
// It sends req at most once, whatever its method. A caller that must get
// through tries again itself. Reading req's body must not block: Do waits for
// it, also past the timeout.
//
// No error, of Do or of reading the body, holds a host's name or address, a
// path or a query, or quotes the server, so a caller may log it.
//
// NOTE: the error of [http.NewRequest] does not pass through here, and holds
// the URL.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	if err := validateURL(req.URL); err != nil {
		// http.Client.Do closes the body also when it fails (net/http).
		if req.Body != nil {
			req.Body.Close() //nolint:errcheck // Nothing was sent, so nothing is lost.
		}
		return nil, err
	}
	response, err := c.http.Do(req)
	if err != nil {
		return nil, redact(req.Context(), err)
	}
	// NOTE: after a 101 net/http hands over the bare connection, which the
	// request's context does not end any more. A server can send one unasked.
	if response.StatusCode == http.StatusSwitchingProtocols {
		response.Body.Close() //nolint:errcheck // Only ends the connection; the answer is refused either way.
		return nil, errExchange
	}
	response.Body = &cappedBody{
		ReadCloser: response.Body,
		redact:     func(err error) error { return redact(req.Context(), err) },
		left:       c.maxBytes,
	}
	return response, nil
}

// validateURL returns an error unless u is an https URL without a user name,
// a password, or an IPv6 zone, amplop's own rule for an address someone else
// chose.
func validateURL(u *url.URL) error {
	if u.Scheme != "https" {
		return errNotHTTPS
	}
	if u.User != nil {
		return errUserInfo
	}
	// A zone, the text after % in an IPv6 address, names a network card of the
	// machine that wrote it. Go takes nearly any text there and repeats it in
	// errors. The URL Standard leaves it out (https://url.spec.whatwg.org/,
	// "Host representation").
	if strings.Contains(u.Hostname(), "%") {
		return errZone
	}
	return nil
}

// redact returns what may be logged of err, the failure of an exchange under
// ctx: ctx's own error if it ended, else which kind err is, and for a network
// failure the system's reason.
//
// NOTE: [http.Client.Do] puts the whole URL in its error. Under it a failed
// lookup and a certificate error name the host, and an answer net/http cannot
// read, e.g. a malformed Location, is quoted.
func redact(ctx context.Context, err error) error {
	// net/http returns the cause a context was ended with, which may be any
	// error, so the context is asked and not err.
	if ended := ctx.Err(); ended != nil {
		return ended
	}
	if timeout, ok := errors.AsType[net.Error](err); ok && timeout.Timeout() {
		return context.DeadlineExceeded
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](err); ok {
		return errCertificate
	}
	if failed, ok := errors.AsType[*net.OpError](err); ok {
		// With an address the name was resolved, and the system's reason is
		// safe. The address is not: it may be as a member typed it.
		if failed.Addr != nil {
			return fmt.Errorf("the connection failed: %w", failed.Err)
		}
		if _, ok := errors.AsType[*net.DNSError](err); ok {
			return errLookup
		}
	}
	return errExchange
}

// cappedBody reads left bytes of its body, then returns [errAnswerTooLarge]
// if more follow.
type cappedBody struct {
	io.ReadCloser
	redact func(error) error
	left   int64 // below zero once more followed
}

// Read reads into p and returns how many bytes it read, never more than are
// left, with [io.EOF] at the body's end, [errAnswerTooLarge] past the cap, or
// what redact leaves of another error.
func (b *cappedBody) Read(p []byte) (int, error) {
	if b.left < 0 {
		return 0, errAnswerTooLarge
	}
	// One byte past the cap tells an answer that ends there from a longer one.
	if int64(len(p))-1 > b.left {
		p = p[:b.left+1]
	}
	n, err := b.ReadCloser.Read(p)
	b.left -= int64(n)
	if b.left < 0 {
		return n - 1, errAnswerTooLarge
	}
	if err != nil && err != io.EOF {
		err = b.redact(err)
	}
	return n, err
}
