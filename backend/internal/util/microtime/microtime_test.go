package microtime

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// [cut] drops the digits below the microsecond and nothing else, on any
// machine.
func TestCut(t *testing.T) {
	at := time.Date(2026, 12, 9, 10, 0, 0, 123_456_789, time.UTC)

	got := cut(at)

	assert.Equal(t, time.Date(2026, 12, 9, 10, 0, 0, 123_456_000, time.UTC), got)
}

// [Now] is cut, and keeps Go's monotonic reading.
func TestNow(t *testing.T) {
	// NOTE: macOS's clock has no digits below the microsecond, so the
	// first check can fail only on Linux.
	for range 1000 {
		require.Zero(t, Now().Nanosecond()%1000)
	}
	assert.Contains(t, Now().String(), " m=")
}
