package httpapi

import (
	"errors"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/attemptlimit"
)

// errThrottled is a feature's refusal of one more attempt.
var errThrottled = errors.New("throttled")

// Retry-After rounds the wait up to whole seconds, never below 1.
func TestRetryAfterSeconds(t *testing.T) {
	for _, c := range []struct {
		wait time.Duration
		want int
	}{
		{time.Nanosecond, 1},
		{time.Second, 1},
		{time.Second + time.Nanosecond, 2},
		{15 * time.Minute, 900},
		{24*time.Hour - time.Second, 86399},
	} {
		t.Run(c.wait.String(), func(t *testing.T) {
			err := RetryAfter(requestProblem(http.StatusTooManyRequests), &attemptlimit.Error{Err: errThrottled, Wait: c.wait})

			headers, ok := errors.AsType[huma.HeadersError](err)
			require.True(t, ok)
			assert.Equal(t, []string{strconv.Itoa(c.want)}, headers.GetHeaders().Values(RetryAfterHeader))
		})
	}
}

// An error without a wait gets no header.
func TestRetryAfterMissing(t *testing.T) {
	err := RetryAfter(requestProblem(http.StatusTooManyRequests), errThrottled)

	_, headers := errors.AsType[huma.HeadersError](err)
	assert.False(t, headers)
}
