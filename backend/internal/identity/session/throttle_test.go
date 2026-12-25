package session

import (
	"net/netip"
	"testing"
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
