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

// Sign-in counts a client by its prefix, so someone with a whole IPv6 /64,
// which one home connection has, is one client whatever address they use.
func TestAttemptFor(t *testing.T) {
	now := time.Date(2026, time.October, 28, 12, 0, 0, 0, time.UTC)
	email := "member@example.com"

	t.Run("two addresses of one /64 are one client", func(t *testing.T) {
		// Given two addresses of one /64.
		first, second := netip.MustParseAddr("2001:db8:1:2::1"), netip.MustParseAddr("2001:db8:1:2:ffff::9")

		// When each tries to sign in.
		one, err := attemptFor(&email, first, now)
		require.NoError(t, err)
		other, err := attemptFor(&email, second, now)
		require.NoError(t, err)

		// Then both count for the same client.
		assert.Equal(t, Attempt{Email: &email, ClientPrefix: "2001:db8:1:2::/64", CreatedAt: now}, one)
		assert.Equal(t, one, other)
	})

	t.Run("an address that is no client's is refused", func(t *testing.T) {
		// Given no address.
		var none netip.Addr

		// When it tries to sign in.
		attempt, err := attemptFor(&email, none, now)

		// Then there is no attempt to count.
		require.ErrorIs(t, err, clientprefix.ErrInvalid)
		assert.Zero(t, attempt)
	})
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
