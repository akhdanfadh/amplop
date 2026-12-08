package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/util/attemptlimit"
)

// RetryAfterHeader says in seconds when a refused request may be sent
// again (RFC 9110, section 10.2.3).
const RetryAfterHeader = "Retry-After"

// RetryAfter returns p with a Retry-After header holding the wait in
// err's [*attemptlimit.Error], from [RetryAfterSeconds]. Without one it
// returns p unchanged.
func RetryAfter(p *Problem, err error) error {
	refusal, ok := errors.AsType[*attemptlimit.Error](err)
	if !ok {
		return p
	}
	return huma.ErrorWithHeaders(p, http.Header{RetryAfterHeader: {RetryAfterSeconds(refusal.Wait)}})
}

// RetryAfterSeconds returns wait as a Retry-After value: whole seconds,
// rounded up, at least 1.
func RetryAfterSeconds(wait time.Duration) string {
	// Rounding down would invite a retry that is still refused.
	seconds := max(1, (wait+time.Second-1)/time.Second)
	return strconv.FormatInt(int64(seconds), 10)
}
