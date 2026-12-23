package identitystore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

// A turn-off waits for a promotion in flight, and then reads the new role:
// an administrator's two-factor is never turned off because they were a
// member a moment before.
func TestDisableTOTPPromotion(t *testing.T) {
	// Given a member with two-factor on, whom a side transaction promotes.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, $2, gen_random_uuid())", f.member, fixtureTime)
	require.NoError(t, err)
	promotion, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer promotion.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = promotion.Exec(t.Context(), "UPDATE users SET role = 'admin' WHERE id = $1", f.member)
	require.NoError(t, err)

	// When they turn it off, and the promotion commits.
	var role account.Role
	disabled := postgrestest.Blocked(t, f.db.pool, func() error {
		return f.db.DisableTOTP(t.Context(), memberid.From(f.member), 0, func(state totp.DisableState) error {
			role = state.Role
			return totp.ErrDisableForbidden
		})
	}, "the turn-off did not wait for the promotion")
	require.NoError(t, promotion.Commit(t.Context()))

	// Then it was asked about an administrator, and its refusal keeps the
	// factor.
	require.ErrorIs(t, postgrestest.Receive(t, disabled, "the turn-off did not end"), totp.ErrDisableForbidden)
	assert.Equal(t, account.RoleAdmin, role)
	var kept bool
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM user_totp WHERE user_id = $1)", f.member).Scan(&kept))
	assert.True(t, kept)
}
