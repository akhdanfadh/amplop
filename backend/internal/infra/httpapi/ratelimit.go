package httpapi

import (
	"net/http"
	"net/netip"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
	"golang.org/x/time/rate"

	"amplop/internal/util/access"
	"amplop/internal/util/clientprefix"
)

const (
	// A flood guard, not a rule people meet: over any 15 minutes it allows
	// more requests (20 + 900) than any per-client limit in the database,
	// so only machine-speed bursts reach it first. One script can use it up
	// for everyone behind the same address, who are refused only while it
	// runs and about a second after.
	requestBurst = 20
	requestRate  = rate.Limit(1) // tokens per second

	// sweepInterval is how often full buckets are deleted.
	sweepInterval = time.Minute
	// maxBuckets caps memory at about 20 MB, however many clients a flood
	// uses.
	maxBuckets = 100_000

	tooManyRequestsType = ProblemPrefix + "too-many-requests"
	rateLimitCause      = "Too many requests from this client in a short time."
)

// rateLimitKey names one client's bucket for one operation.
type rateLimitKey struct {
	operation string       // the operation's ID
	client    netip.Prefix // from [clientprefix.Parse]
}

// rateLimiter keeps a token bucket per operation and client, in memory.
type rateLimiter struct {
	mu        sync.Mutex
	buckets   map[rateLimitKey]*rate.Limiter
	now       func() time.Time
	lastSweep time.Time
}

// newRateLimiter returns a [rateLimiter] that reads time from now.
func newRateLimiter(now func() time.Time) *rateLimiter {
	return &rateLimiter{buckets: map[rateLimitKey]*rate.Limiter{}, now: now, lastSweep: now()}
}

// take spends one of key's tokens and returns zero, or, when none is left,
// how long until one is.
func (l *rateLimiter) take(key rateLimitKey) time.Duration {
	l.mu.Lock()
	defer l.mu.Unlock()

	now := l.now()
	if now.Sub(l.lastSweep) >= sweepInterval {
		l.sweep(now)
	}
	bucket, ok := l.buckets[key]
	if !ok {
		// Full: make room now, or refuse new clients until a sweep can.
		if len(l.buckets) >= maxBuckets {
			l.sweep(now)
		}
		if len(l.buckets) >= maxBuckets {
			return time.Second
		}
		bucket = rate.NewLimiter(requestRate, requestBurst)
		l.buckets[key] = bucket
	}
	if bucket.AllowN(now, 1) {
		return 0
	}
	missing := 1 - bucket.TokensAt(now)
	return time.Duration(missing / float64(requestRate) * float64(time.Second))
}

// sweep keeps only the buckets that are not full at now. A full bucket acts
// like a missing one, so nothing is lost. A new map frees the memory, which
// deleting from a Go map does not.
func (l *rateLimiter) sweep(now time.Time) {
	l.lastSweep = now
	kept := make(map[rateLimitKey]*rate.Limiter, len(l.buckets)/2)
	for key, bucket := range l.buckets {
		if bucket.TokensAt(now) < requestBurst {
			kept[key] = bucket
		}
	}
	l.buckets = kept
}

// rateLimited reports whether op is one [withRateLimit] limits: a write anyone
// can send without a session.
func rateLimited(op *huma.Operation) bool {
	return operationAccess(op) == access.Public && op.Method != http.MethodGet
}

// withRateLimit answers 429 with Retry-After when a request's client has used
// up its budget for a [rateLimited] operation, and passes every other request
// on.
//
// DESIGN: The database limits of sign-in and setup decide outcomes, but sit
// behind a lock or a password hash, so refusing a flood there still costs a
// connection per request. This refuses in memory first. It counts per
// process and forgets on restart, which suits a flood guard; the exact
// counts stay in the database.
func withRateLimit(limiter *rateLimiter) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		op := ctx.Operation()
		if !rateLimited(op) {
			next(ctx)
			return
		}
		ginCtx := humagin.Unwrap(ctx)
		// Only a non-TCP listener lacks an address, which Parse refuses. The
		// request then passes unlimited; operations that need the address
		// refuse it themselves.
		client, err := clientprefix.Parse(selectedAddr(ginCtx))
		if err != nil {
			next(ctx)
			return
		}

		wait := limiter.take(rateLimitKey{operation: op.OperationID, client: client})
		if wait == 0 {
			next(ctx)
			return
		}
		ginCtx.Header(RetryAfterHeader, RetryAfterSeconds(wait))
		writeProblem(ginCtx, tooManyRequestsProblem())
	}
}

// tooManyRequestsProblem is the response [withRateLimit] sends.
func tooManyRequestsProblem() *Problem {
	return NewProblem(http.StatusTooManyRequests, tooManyRequestsType, "Too many requests", "Too many requests in a short time.")
}
