package identitystore

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// Code attempts reserved at once count one after the other, so together
// they cannot pass a limit that each one alone still fits.
func TestReserveTOTPAttemptParallel(t *testing.T) {
	// Given a member with no attempt, and a reservation held once it counted
	// none.
	f := newMemberAccounts(t)
	full := errors.New("limit reached")
	reserve := func(check func(earlier []time.Time) error) error {
		return reserveCode(t, f.db, f.member, fixtureTime, check)
	}
	finish := postgrestest.HoldInCallback(t, f.conn, func(pause func() error) error {
		return reserve(func([]time.Time) error { return pause() })
	})

	// When a second runs beside it, under a limit of one, and the first
	// commits.
	second := postgrestest.Blocked(t, f.db.pool, func() error {
		return reserve(func(earlier []time.Time) error {
			if len(earlier) >= 1 {
				return full
			}
			return nil
		})
	}, "the second reservation did not wait for the first")
	require.NoError(t, finish())

	// Then it counts the first and is refused.
	require.ErrorIs(t, postgrestest.Receive(t, second, "the second reservation did not end"), full)
	assert.Equal(t, 1, rowCount(t, f.conn, countAccountCodes, f.member))
}
