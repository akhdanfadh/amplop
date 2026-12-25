package session

import (
	"context"
	"net/netip"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/clientprefix"
)

// An address that is no client's makes no attempt to count.
func TestAttemptForInvalidAddress(t *testing.T) {
	// Given no address.
	var none netip.Addr

	// When it tries to sign in.
	attempt, err := attemptFor(new("member@example.com"), none, time.Date(2026, time.October, 28, 12, 0, 0, 0, time.UTC))

	// Then there is no attempt to count.
	require.ErrorIs(t, err, clientprefix.ErrInvalid)
	assert.Zero(t, attempt)
}

// An attempt is given back with a context that outlives its request, so one
// whose client has gone is still given back, but ends after
// [releaseTimeout], so a stuck database holds no request open.
func TestReleaseContext(t *testing.T) {
	// The clock of a synctest bubble is fake, so nothing waits.
	synctest.Test(t, func(t *testing.T) {
		// Given a request that has already ended.
		type key struct{}
		request, end := context.WithCancel(context.WithValue(t.Context(), key{}, "the request's value"))
		end()

		// When its attempt is to be given back.
		release, cancel := releaseContext(request)
		defer cancel()

		// Then the context is open, with the request's values, until the
		// bound.
		require.NoError(t, release.Err())
		assert.Equal(t, "the request's value", release.Value(key{}))
		time.Sleep(releaseTimeout - time.Nanosecond)
		synctest.Wait()
		require.NoError(t, release.Err())
		time.Sleep(time.Nanosecond)
		synctest.Wait()
		assert.ErrorIs(t, release.Err(), context.DeadlineExceeded)
	})
}
