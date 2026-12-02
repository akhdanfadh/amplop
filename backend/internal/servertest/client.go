package servertest

import (
	"net/http"
	"net/http/cookiejar"
	"testing"

	"github.com/stretchr/testify/require"
)

// fetchHeaders are the Fetch Metadata headers the web app's fetch() calls
// carry, which amplop's cross-origin and fetch destination checks read.
var fetchHeaders = map[string]string{
	"Sec-Fetch-Site": "same-origin",
	"Sec-Fetch-Mode": "cors",
	"Sec-Fetch-Dest": "empty",
}

// NewClient returns a client that sends requests as the web app's fetch()
// calls do, signed in as no one, with every answer checked against the API
// spec ([SpecCheck]), whose failures fail t.
//
// It sends Sec-Fetch-Site same-origin, Sec-Fetch-Mode cors, and
// Sec-Fetch-Dest empty, unless a request sets one itself; a request that
// sets one to "" sends none. It keeps the cookies the server sets, e.g. a
// session's: Go's cookie jar sends a Secure cookie over plain http to a
// loopback address. It does not follow redirects: a test reads the
// answer's Location itself. Its idle connections close when t ends, before
// the cleanups of anything t started earlier, e.g. the server.
//
// Make it with the test that started the app, or another test that
// outlives its use: a spec failure reported to a test that has ended
// panics.
func NewClient(t testing.TB) *http.Client {
	t.Helper()
	jar, err := cookiejar.New(nil)
	require.NoError(t, err)
	client := &http.Client{
		Jar:       jar,
		Transport: SpecCheck(t, browserFetch{next: newTransport()}),
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	t.Cleanup(client.CloseIdleConnections)
	return client
}

// newTransport returns a transport of the client's own, so closing its idle
// connections closes no other client's.
//
// DESIGN: a transport may dial a connection that no request ends up using.
// Go's server counts such a connection as busy until it is 5 seconds old,
// the whole of the server's shutdown budget, so a server stopped while one
// is open fails to stop in time. Closing the client's idle connections,
// unused ones included, before the server stops avoids that.
func newTransport() *http.Transport {
	return http.DefaultTransport.(*http.Transport).Clone()
}

// browserFetch adds the web app's [fetchHeaders] to each request that does
// not set them, and drops those a request sets to "".
type browserFetch struct {
	next http.RoundTripper
}

func (b browserFetch) RoundTrip(r *http.Request) (*http.Response, error) {
	// A RoundTripper must not change the request it is given.
	r = r.Clone(r.Context())
	for name, value := range fetchHeaders {
		values, set := r.Header[name]
		switch {
		case !set:
			r.Header.Set(name, value)
		case len(values) == 1 && values[0] == "":
			r.Header.Del(name)
		}
	}
	return b.next.RoundTrip(r)
}

// CloseIdleConnections closes the idle connections of the transport it
// wraps, which [http.Client.CloseIdleConnections] calls.
func (b browserFetch) CloseIdleConnections() {
	closeIdle(b.next)
}

// closeIdle closes next's idle connections if next can.
func closeIdle(next http.RoundTripper) {
	if c, ok := next.(interface{ CloseIdleConnections() }); ok {
		c.CloseIdleConnections()
	}
}
