package google

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"
)

const (
	// requestTimeout bounds each call to Google, including reading its
	// answer.
	requestTimeout = 30 * time.Second
	// dialTimeout bounds opening a connection.
	dialTimeout = 10 * time.Second
)

// reach is where the HTTP client may connect.
type reach int

const (
	// reachAny connects wherever Google's names resolve.
	reachAny reach = iota
	// reachLoopback connects only to this machine, for a base URL.
	reachLoopback
)

// errNotLoopback means a base URL's name resolved off this machine.
var errNotLoopback = errors.New("google base url resolved to an address off this machine")

// httpClient returns the client that carries codes and tokens, connecting
// only where reach allows and giving each request timeout to finish. It
// follows no redirects.
func httpClient(reach reach, timeout time.Duration) *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Config checks a base URL's text; this checks where a connection goes,
	// so a name that resolves off this machine, or a proxy, gets nothing.
	if reach == reachLoopback {
		dialer := &net.Dialer{Timeout: dialTimeout, Control: dialLoopback}
		transport.DialContext = dialer.DialContext
		transport.Proxy = nil
	}
	return &http.Client{
		Transport: timeoutTransport{base: transport, timeout: timeout},
		// A redirect would carry the code or token to wherever it points.
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
}

// timeoutTransport sends each request over base with its own deadline,
// timeout from now, which lasts until its answer's body is closed, so it
// bounds connecting, sending, and reading the answer.
//
// NOTE: it replaces [http.Client.Timeout]. For a transport net/http does
// not know, such as [oauth2.Transport], that timeout cancels through the
// deprecated [http.Request.Cancel] and calls
// [oauth2.Transport.CancelRequest], which x/oauth2 keeps only to log that
// it does nothing (golang/oauth2#487, closed "not planned"). A context is
// Go's one supported way.
type timeoutTransport struct {
	base    http.RoundTripper
	timeout time.Duration
}

// RoundTrip sends req over base, with the deadline added to its context.
func (t timeoutTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(req.Context(), t.timeout)
	response, err := t.base.RoundTrip(req.WithContext(ctx))
	if err != nil {
		cancel()
		return nil, err
	}
	response.Body = &releasingBody{ReadCloser: response.Body, release: cancel}
	return response, nil
}

// releasingBody is an answer's body that releases its request's deadline
// when closed.
type releasingBody struct {
	io.ReadCloser
	release context.CancelFunc
}

// Close closes the body, then releases the deadline.
func (b *releasingBody) Close() error {
	err := b.ReadCloser.Close()
	b.release()
	return err
}

// maxTokenAnswer bounds one answer of the token endpoint, as x/oauth2 does
// when it reads one.
const maxTokenAnswer = 1 << 20

// wholeTransport sends requests over base and returns each answer with its
// body read whole, at most [maxTokenAnswer] bytes of it, so that a failure in
// the middle of an answer is the transport's error, with its cause.
//
// NOTE: x/oauth2 keeps only the text of an error it meets while it reads a
// body, so its caller can neither compare the cause nor tell it from an
// error that quotes the answer.
type wholeTransport struct {
	base http.RoundTripper
}

// RoundTrip sends req over the base transport and returns its answer, or the
// error that sending it or reading the answer met.
func (t wholeTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	res, err := t.base.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	body, err := io.ReadAll(io.LimitReader(res.Body, maxTokenAnswer))
	if err != nil {
		return nil, err
	}
	res.Body = io.NopCloser(bytes.NewReader(body))
	return res, nil
}

// redactTransport returns err, a failed call to Google, without the text of
// Google's answer. A transport error keeps its operation and amplop's own
// request URL, and its cause as [transportCause] leaves it, with unusable
// for one that may quote the answer; any other error is such a cause itself.
//
// NOTE: net/http also reports an answer it cannot parse, e.g. a malformed
// Content-Length or Location, as a [*url.Error] whose cause quotes it.
func redactTransport(err, unusable error) error {
	if failed, ok := errors.AsType[*url.Error](err); ok {
		return &url.Error{Op: failed.Op, URL: failed.URL, Err: transportCause(failed.Err, unusable)}
	}
	return transportCause(err, unusable)
}

// transportCause returns cause, a transport failure or the context's
// error, when it cannot hold Google's answer: the context's end, which
// callers compare, a timeout, a network failure, a connection closed too
// early, or a certificate this machine does not trust. It returns
// [errResponseTooLarge] for an answer past the cap, and unusable otherwise.
func transportCause(cause, unusable error) error {
	if errors.Is(cause, context.Canceled) || errors.Is(cause, context.DeadlineExceeded) {
		return cause
	}
	// amplop's own cap, which quotes nothing; a caller compares it.
	if errors.Is(cause, errResponseTooLarge) {
		return errResponseTooLarge
	}
	if errors.Is(cause, io.EOF) || errors.Is(cause, io.ErrUnexpectedEOF) {
		return cause
	}
	if _, ok := errors.AsType[*net.OpError](cause); ok {
		return cause
	}
	if _, ok := errors.AsType[*tls.CertificateVerificationError](cause); ok {
		return cause
	}
	if timeout, ok := errors.AsType[net.Error](cause); ok && timeout.Timeout() {
		return cause
	}
	return unusable
}

// dialLoopback returns an error unless address, the resolved IP and port
// about to be dialed, is on this machine.
func dialLoopback(_, address string, _ syscall.RawConn) error {
	addrPort, err := netip.ParseAddrPort(address)
	if err != nil || !addrPort.Addr().Unmap().IsLoopback() {
		return errNotLoopback
	}
	return nil
}
