package httpapi

import (
	"bytes"
	"context"
	"log/slog"
	"maps"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/clientprefix"
	"amplop/internal/util/microtime"
)

// testClock is a clock tests move by hand.
type testClock struct{ now time.Time }

func (c *testClock) read() time.Time { return c.now }

func newTestLimiter() (*rateLimiter, *testClock) {
	clock := &testClock{now: time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)}
	return newRateLimiter(clock.read), clock
}

var (
	limitedClient = netip.MustParseAddr("192.0.2.1")
	otherClient   = netip.MustParseAddr("192.0.2.2")
)

// keyFor returns the key of client's bucket for operation.
func keyFor(operation string, client netip.Addr) rateLimitKey {
	prefix, err := clientprefix.Parse(client)
	if err != nil {
		panic(err)
	}
	return rateLimitKey{operation: operation, client: prefix}
}

func TestRateLimiterBudget(t *testing.T) {
	limiter, clock := newTestLimiter()
	key := keyFor("createSession", limitedClient)

	// A burst passes, then one more waits for the next token.
	for i := range requestBurst {
		require.Zero(t, limiter.take(key), "request %d", i+1)
	}
	assert.Equal(t, time.Second, limiter.take(key))

	// Another operation or client has its own bucket.
	assert.Zero(t, limiter.take(keyFor("createFirstAdmin", limitedClient)))
	assert.Zero(t, limiter.take(keyFor("createSession", otherClient)))

	// A token comes back each second, and a refusal spends none.
	clock.now = clock.now.Add(500 * time.Millisecond)
	assert.Equal(t, 500*time.Millisecond, limiter.take(key))
	clock.now = clock.now.Add(500 * time.Millisecond)
	assert.Zero(t, limiter.take(key))
	assert.Equal(t, time.Second, limiter.take(key))
}

// A sweep keeps only buckets that are not full, and runs once per interval.
func TestRateLimiterSweep(t *testing.T) {
	limiter, clock := newTestLimiter()
	start := clock.now
	idle := keyFor("createSession", limitedClient)
	busy := keyFor("createSession", otherClient)
	fresh := keyFor("createFirstAdmin", limitedClient)

	limiter.take(idle)
	clock.now = start.Add(sweepInterval - time.Second)
	for range requestBurst {
		limiter.take(busy)
	}
	// Before the interval, idle stays, though it is full again.
	limiter.take(busy)
	assert.Len(t, limiter.buckets, 2)

	clock.now = start.Add(sweepInterval)
	limiter.take(fresh)
	assert.ElementsMatch(t, []rateLimitKey{busy, fresh}, slices.Collect(maps.Keys(limiter.buckets)))

	// The next sweep waits a whole interval again.
	clock.now = start.Add(2*sweepInterval - time.Second)
	limiter.take(busy)
	assert.Contains(t, limiter.buckets, fresh)
	clock.now = start.Add(2 * sweepInterval)
	limiter.take(busy)
	assert.NotContains(t, limiter.buckets, fresh)
}

// At the cap, a new client waits until a sweep can make room.
func TestRateLimiterCap(t *testing.T) {
	limiter, clock := newTestLimiter()
	for i := range maxBuckets {
		client := netip.AddrFrom4([4]byte{10, byte(i >> 16), byte(i >> 8), byte(i)})
		limiter.take(keyFor("createSession", client))
	}
	newcomer := keyFor("createSession", limitedClient)

	assert.Equal(t, time.Second, limiter.take(newcomer))
	assert.Len(t, limiter.buckets, maxBuckets)

	// A second later every bucket is full again, so the sweep empties them.
	clock.now = clock.now.Add(time.Second)
	assert.Zero(t, limiter.take(newcomer))
	assert.Len(t, limiter.buckets, 1)
}

// otherWritePath is where [testAPI] registers a second public write.
const otherWritePath = "/test/other-writes"

// testAPI returns an API with the test-only write, and a second public
// write at [otherWritePath], whose rate limit reads a clock the test
// moves. It logs to logger.
func testAPI(logger *slog.Logger) (*API, *testClock) {
	clock := &testClock{now: microtime.Now()}
	api := newTestWriteAPIWith(logger, &testWrites{}, Options{Now: clock.read})
	huma.Register(api.Public(), huma.Operation{
		OperationID:   "createOtherTestWrite",
		Method:        http.MethodPost,
		Path:          otherWritePath,
		DefaultStatus: http.StatusCreated,
	}, func(_ context.Context, in *struct{ Body testWriteBody }) (*Output[testWriteBody], error) {
		return Data(in.Body), nil
	})
	return api, clock
}

// sendEmpty posts an empty object to path from peer, with forwardedFor in
// X-Forwarded-For unless it is empty. Validation answers 422 unless the rate
// limit answers first.
func sendEmpty(api *API, path, peer, forwardedFor string) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, Prefix+path, strings.NewReader(`{}`))
	request.RemoteAddr = peer + ":1234"
	if forwardedFor != "" {
		request.Header.Set("X-Forwarded-For", forwardedFor)
	}
	request.Header.Set("Origin", "http://"+request.Host)
	request.Header.Set("Content-Type", "application/json")

	response := httptest.NewRecorder()
	api.Handler().ServeHTTP(response, request)
	return response
}

func TestWithRateLimit(t *testing.T) {
	api, clock := testAPI(discard)
	client := limitedClient.String()

	for i := range requestBurst {
		require.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, client, "").Code, "request %d", i+1)
	}
	refused := sendEmpty(api, testWritePath, client, "")

	require.Equal(t, http.StatusTooManyRequests, refused.Code)
	assert.Equal(t, "1", refused.Header().Get(RetryAfterHeader))
	assert.Equal(t, ProblemContentType, refused.Header().Get("Content-Type"))
	body := decodeJSON(t, refused.Body.Bytes())
	assert.Equal(t, tooManyRequestsType, body["type"])
	assert.Equal(t, "Too many requests in a short time.", body["detail"])

	// Another client, or another operation, is unaffected.
	assert.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, otherClient.String(), "").Code)
	assert.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, otherWritePath, client, "").Code)

	// A second later, one more request fits.
	clock.now = clock.now.Add(time.Second)
	assert.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, client, "").Code)
}

// A request whose client has no address passes unlimited, rather than
// sharing one count with every other such request.
func TestRateLimitNoAddress(t *testing.T) {
	api, _ := testAPI(discard)

	for i := range requestBurst + 1 {
		require.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, "invalid", "").Code, "request %d", i+1)
	}
}

// A peer whose address has a zone, e.g. a link-local IPv6 one, has a
// budget like any client.
func TestRateLimitZonedPeer(t *testing.T) {
	// Given such a peer that has used up its burst.
	api, _ := testAPI(discard)
	const peer = "[fe80::1%lo0]"
	for i := range requestBurst {
		require.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, peer, "").Code, "request %d", i+1)
	}

	// When it sends one more.
	response := sendEmpty(api, testWritePath, peer, "")

	// Then it is refused.
	assert.Equal(t, http.StatusTooManyRequests, response.Code)
}

// The client is the address Gin trusts: the forwarded one from a trusted
// proxy, the connection's own otherwise. A refused request's log line names
// that client, by the prefix it is counted by.
func TestRateLimitBehindProxy(t *testing.T) {
	const proxy, stranger = "192.0.2.100", "192.0.2.50"
	var out bytes.Buffer
	api, _ := testAPI(slog.New(slog.NewJSONHandler(&out, nil)))
	require.NoError(t, api.SetTrustedProxies([]string{proxy + "/32"}))

	// Each client behind the proxy has its own budget.
	for i := range requestBurst + 1 {
		forwarded := "198.51.100." + strconv.Itoa(i+1)
		assert.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, proxy, forwarded).Code, forwarded)
	}

	// Nor by rotating addresses within its IPv6 /64.
	for i := range requestBurst {
		forwarded := "2001:db8:1:2::" + strconv.Itoa(i+1)
		require.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, proxy, forwarded).Code, forwarded)
	}
	assert.Equal(t, http.StatusTooManyRequests, sendEmpty(api, testWritePath, proxy, "2001:db8:1:2::99").Code)

	// A peer that is not trusted cannot escape by forging the header.
	for i := range requestBurst {
		forwarded := "203.0.113." + strconv.Itoa(i+1)
		require.Equal(t, http.StatusUnprocessableEntity, sendEmpty(api, testWritePath, stranger, forwarded).Code, forwarded)
	}
	assert.Equal(t, http.StatusTooManyRequests, sendEmpty(api, testWritePath, stranger, "203.0.113.99").Code)

	// The two refusals' lines name the client behind the proxy, and the
	// peer that forged the header.
	var refused []any
	for _, line := range logLines(t, &out) {
		if line["status"] == float64(http.StatusTooManyRequests) {
			refused = append(refused, line["client"])
		}
	}
	assert.Equal(t, []any{"2001:db8:1:2::/64", stranger + "/32"}, refused)
}
