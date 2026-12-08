package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/util/attemptlimit"
)

// RetryAfterHeader says in seconds when a refused request may be sent
// again (RFC 9110, section 10.2.3).
const RetryAfterHeader = "Retry-After"

const signInThrottledType = ProblemPrefix + "sign-in-throttled"

// throttleProblem maps shared setup and sign-in throttling to safe text, with
// a Retry-After header when err carries a wait.
func throttleProblem(err error) error {
	if errors.Is(err, session.ErrThrottled) {
		return RetryAfter(NewProblem(http.StatusTooManyRequests, signInThrottledType, "Too many attempts", "Too many failed attempts."), err)
	}

	return err
}

const totpThrottledType = ProblemPrefix + "totp-throttled"

// totpThrottleProblem maps code throttling to safe text, with a Retry-After
// header when err carries a wait.
func totpThrottleProblem(err error) error {
	if errors.Is(err, totp.ErrThrottled) {
		return RetryAfter(NewProblem(http.StatusTooManyRequests, totpThrottledType, "Too many code attempts", "Too many failed code attempts."), err)
	}

	return err
}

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
