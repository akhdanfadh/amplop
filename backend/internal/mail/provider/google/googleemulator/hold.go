package googleemulator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httputil"
	"net/url"
	"slices"
	"strconv"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

const (
	// emulatorHeader names, for the control server, the emulator a
	// request is for.
	emulatorHeader = "Emulator-Instance"
	// maxStatus is the highest HTTP status code (RFC 9110 section 15).
	maxStatus = 599
	// holdWait bounds each wait of a [HeldReply] for its request. A
	// request reaches the emulator in milliseconds; the bound only decides
	// how long a failing test takes to say so.
	holdWait = 10 * time.Second
)

// errDropped is the proxy's reason for a reply the test dropped.
var errDropped = errors.New("googleemulator: the test dropped the reply")

// HeldReply is the reply to one request, held between the emulator and
// the client by [Emulator.Hold]. Its methods are called from the test's
// own goroutine.
type HeldReply struct {
	method, path string

	// arrived is closed once the request matched, after err is set.
	arrived chan struct{}
	// err is why the request got no reply to hold, e.g. the emulator
	// could not be reached; nil once the reply is held.
	err error
	// decided turns true at the first [HeldReply.Release],
	// [HeldReply.Drop], [HeldReply.Answer], or [HeldReply.Refuse], or at the
	// test's end, which then sends on decision what the client gets.
	decided  atomic.Bool
	decision chan verdict
}

// verdict is what the client gets for a held reply: a status of
// verdictDrop, verdictRelease, or, for any other value, a reply with that
// HTTP status and body, empty for [HeldReply.Answer], sent in place of the
// held one.
type verdict struct {
	status int
	body   []byte
}

const (
	// verdictDrop closes the client's connection with no reply.
	verdictDrop = -1
	// verdictRelease sends the held reply on.
	verdictRelease = 0
)

// Hold holds the reply to the next request with method and path, e.g.
// "POST" and "/gmail/v1/users/me/messages/send": the request reaches the
// emulator, which acts on it and answers, and the answer waits in the
// proxy until [HeldReply.Release], [HeldReply.Drop], [HeldReply.Answer],
// or [HeldReply.Refuse]. Other requests, later ones with the same method
// and path included, pass. A test forces a failure at Gmail's edge with
// it, e.g. Gmail sending a message whose answer never reaches amplop.
//
// When the test ends, a reply still held is dropped, and the test fails
// if no request matched or the matched one got no reply to hold. An
// answer the emulator gives from the headers alone, e.g. a 401 to a call
// without a token, is a reply to hold if it comes before the client's body
// breaks off.
//
// Call Hold after starting anything whose cleanup waits for the held
// request, such as the server under test: cleanups run last first, and
// only Hold's own cleanup lets a held reply go.
//
// NOTE: Go's [http.Transport] sends a request again when its connection
// was used before and closes with no answer, if the request has no body
// (or can make it again) and is a GET, HEAD, OPTIONS, or TRACE, or carries
// an Idempotency-Key or X-Idempotency-Key header. After
// [HeldReply.Drop], such a request's second try is not held: the client
// gets the emulator's answer to it.
func (e *Emulator) Hold(t testing.TB, method, path string) *HeldReply {
	t.Helper()

	h := &HeldReply{method: method, path: path, arrived: make(chan struct{}), decision: make(chan verdict, 1)}
	e.mu.Lock()
	e.holds = append(e.holds, h)
	e.mu.Unlock()
	t.Cleanup(func() {
		// A hold still listed matched no request: [Emulator.claim] removes
		// the one it matches, before that request reaches the emulator.
		e.mu.Lock()
		unmatched := slices.Contains(e.holds, h)
		e.holds = slices.DeleteFunc(e.holds, func(other *HeldReply) bool { return other == h })
		e.mu.Unlock()
		h.decide(verdict{status: verdictDrop})
		if t.Failed() {
			return
		}
		if unmatched {
			t.Errorf("no %s %s request reached the Google emulator while its reply was held", method, path)
			return
		}
		// A matched request has closed arrived, or will once its round trip
		// ends; one in flight at the test's end is not waited for.
		select {
		case <-h.arrived:
			if h.err != nil {
				t.Errorf("%s %s got no reply to hold: %v", method, path, h.err)
			}
		default:
		}
	})
	return h
}

// Accepted waits until the request has reached the emulator and its reply
// is held. It fails the test if no such request comes within holdWait, or
// if the request got no reply to hold.
func (h *HeldReply) Accepted(t testing.TB) {
	t.Helper()

	timer := time.NewTimer(holdWait)
	defer timer.Stop()
	select {
	case <-h.arrived:
	case <-timer.C:
		require.FailNow(t, fmt.Sprintf("no %s %s request reached the Google emulator within %s", h.method, h.path, holdWait))
	}
	require.NoError(t, h.err, "%s %s got no reply to hold", h.method, h.path)
}

// Release waits as [HeldReply.Accepted] does, then sends the held reply
// on to the client. It fails the test if the reply was already released,
// dropped, answered, or refused.
func (h *HeldReply) Release(t testing.TB) {
	t.Helper()

	h.Accepted(t)
	require.True(t, h.decide(verdict{status: verdictRelease}), "the held reply was already released, dropped, answered, or refused")
}

// Drop waits as [HeldReply.Accepted] does, then closes the client's
// connection instead of replying, so the client never learns that the
// emulator acted on the request. It fails the test if the reply was
// already released, dropped, answered, or refused.
func (h *HeldReply) Drop(t testing.TB) {
	t.Helper()

	h.Accepted(t)
	require.True(t, h.decide(verdict{status: verdictDrop}), "the held reply was already released, dropped, answered, or refused")
}

// Answer waits as [HeldReply.Accepted] does, then sends the client an
// empty reply with status in place of the held one, e.g.
// [http.StatusNotFound] for history Gmail no longer keeps, which the
// emulator never answers itself. The emulator has acted on the request
// all the same. It fails the test if the reply was already released,
// dropped, answered, or refused, or if status is not a final HTTP status.
func (h *HeldReply) Answer(t testing.TB, status int) {
	t.Helper()

	h.replace(t, verdict{status: status})
}

// Refuse waits as [HeldReply.Accepted] does, then sends the client Gmail's
// error with status and reason in place of the held reply, in the form its
// "Resolve errors" guide shows for a limit, e.g. 403 and
// dailyLimitExceeded, which the emulator never answers itself. The emulator
// has acted on the request all the same. It fails the test as
// [HeldReply.Answer] does.
func (h *HeldReply) Refuse(t testing.TB, status int, reason string) {
	t.Helper()

	body, err := json.Marshal(map[string]any{"error": map[string]any{
		"code":    status,
		"message": "refused",
		"errors":  []map[string]string{{"domain": "usageLimits", "reason": reason, "message": "refused"}},
	}})
	require.NoError(t, err)
	h.replace(t, verdict{status: status, body: body})
}

// replace sends the client v in place of the held reply, once it is held.
func (h *HeldReply) replace(t testing.TB, v verdict) {
	t.Helper()

	// A 1xx is interim, not a reply a client ends on.
	require.True(t, v.status >= http.StatusOK && v.status <= maxStatus, "status %d is not a final HTTP status", v.status)
	h.Accepted(t)
	require.True(t, h.decide(v), "the held reply was already released, dropped, answered, or refused")
}

// decide sends v on to the held request. It reports false, deciding
// nothing, if the reply's fate was decided before.
func (h *HeldReply) decide(v verdict) bool {
	if !h.decided.CompareAndSwap(false, true) {
		return false
	}
	h.decision <- v
	return true
}

// proxy returns the handler that passes each request to the emulator with
// id behind control, holding the replies [Emulator.Hold] asks for.
func (e *Emulator) proxy(control *url.URL, id string) http.Handler {
	return &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			r.SetURL(control)
			r.Out.Header.Set(emulatorHeader, id)
		},
		Transport: holding{e},
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
			if errors.Is(err, errDropped) {
				// The server closes the connection without a reply, and logs
				// nothing ([http.ErrAbortHandler]).
				panic(http.ErrAbortHandler)
			}
			// The body names the cause, which a test's failure then shows.
			http.Error(w, "googleemulator proxy: "+err.Error(), http.StatusBadGateway)
		},
	}
}

// holding is the proxy's transport: it holds the reply to a request an
// unmatched [HeldReply] of e asks for, and passes every other one.
type holding struct {
	e *Emulator
}

func (h holding) RoundTrip(r *http.Request) (*http.Response, error) {
	h.e.count(r.Method, r.URL.Path)
	held := h.e.claim(r.Method, r.URL.Path)
	resp, err := http.DefaultTransport.RoundTrip(r)
	if held == nil {
		return resp, err
	}

	// 1. Read the whole reply, so the emulator has finished with the
	// request before Accepted returns.
	if err == nil {
		var body []byte
		body, err = io.ReadAll(resp.Body)
		resp.Body.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
		resp.Body = io.NopCloser(bytes.NewReader(body))
	}
	held.err = err
	close(held.arrived)
	if err != nil {
		return nil, err
	}

	// 2. Wait for the test's decision, or for the client to give up.
	select {
	case v := <-held.decision:
		switch v.status {
		case verdictDrop:
			return nil, errDropped
		case verdictRelease:
			return resp, nil
		default:
			header := http.Header{}
			if len(v.body) > 0 {
				header.Set("Content-Type", "application/json")
			}
			return &http.Response{
				Status:     strconv.Itoa(v.status) + " " + http.StatusText(v.status),
				StatusCode: v.status,
				Proto:      resp.Proto,
				ProtoMajor: resp.ProtoMajor,
				ProtoMinor: resp.ProtoMinor,
				Header:     header,
				Body:       io.NopCloser(bytes.NewReader(v.body)),
				Request:    r,
			}, nil
		}
	case <-r.Context().Done():
		return nil, r.Context().Err()
	}
}

// count adds one to the requests with method and path.
func (e *Emulator) count(method, path string) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.requests[request{method, path}]++
}

// claim returns the oldest unmatched hold for method and path, which no
// later request can then match, or nil if there is none.
func (e *Emulator) claim(method, path string) *HeldReply {
	e.mu.Lock()
	defer e.mu.Unlock()
	for i, h := range e.holds {
		if h.method == method && h.path == path {
			e.holds = slices.Delete(e.holds, i, i+1)
			return h
		}
	}
	return nil
}
