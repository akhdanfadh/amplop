package identitystore

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/totp"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// A second write of a member's factor waits for the first, even while the
// member has no factor row to lock yet, and then reads what it committed.
func TestUpdateTOTPSerializes(t *testing.T) {
	// Given a member's first factor write, held before it saves.
	f := newMemberAccounts(t)
	written := func(lastStep int64) *totp.Factor {
		return &totp.Factor{Secret: encryption.SealedFrom("1", []byte("ciphertext")), LastStep: lastStep, StartedAt: fixtureTime}
	}
	finish := postgrestest.HoldInCallback(t, f.conn, func(pause func() error) error {
		return f.db.UpdateTOTP(t.Context(), memberid.From(f.member), func(totp.Record) (totp.Change, error) {
			return totp.Change{Factor: written(1)}, pause()
		})
	})

	// When a second write runs beside it, and the first commits.
	var read *totp.Factor
	second := postgrestest.Blocked(t, f.db.pool, func() error {
		return f.db.UpdateTOTP(t.Context(), memberid.From(f.member), func(current totp.Record) (totp.Change, error) {
			read = current.Factor
			return totp.Change{Factor: written(2)}, nil
		})
	}, "the second write did not wait for the first")
	require.NoError(t, finish())
	require.NoError(t, postgrestest.Receive(t, second, "the second write did not end"))

	// Then it read the first's factor, and its own is saved.
	require.NotNil(t, read, "the second write read no factor")
	assert.Equal(t, int64(1), read.LastStep)
	var saved int64
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT last_step FROM user_totp WHERE user_id = $1", f.member).Scan(&saved))
	assert.Equal(t, int64(2), saved)
}

// A cancel waits for a transaction that holds the member's row, e.g. a
// finish of the same enrollment, and is asked about the factor as that one
// left it, so it never deletes a factor confirmed meanwhile.
func TestCancelTOTPWaitsForMember(t *testing.T) {
	// Given a member's enrollment, and a side transaction that holds their
	// row.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at) VALUES ($1, '1', 'ciphertext', $2)", f.member, fixtureTime)
	require.NoError(t, err)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE id = $1 FOR UPDATE", f.member)
	require.NoError(t, err)

	// When the enrollment is cancelled, and the holder confirms the factor.
	refused := errors.New("cancel refused by the test")
	var checked *totp.Factor
	cancelled := postgrestest.Blocked(t, f.db.pool, func() error {
		return f.db.CancelTOTP(t.Context(), memberid.From(f.member), func(current *totp.Factor) error {
			checked = current
			return refused
		})
	}, "the cancel did not wait for the member's row")
	_, err = holder.Exec(t.Context(), "UPDATE user_totp SET confirmed_at = $2 WHERE user_id = $1", f.member, fixtureTime)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))

	// Then it was asked about the confirmed factor, which its refusal keeps.
	require.ErrorIs(t, postgrestest.Receive(t, cancelled, "the cancel did not end"), refused)
	require.NotNil(t, checked)
	assert.NotNil(t, checked.ConfirmedAt, "the cancel checked the factor as it was before the wait")
	var kept bool
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM user_totp WHERE user_id = $1)", f.member).Scan(&kept))
	assert.True(t, kept)
}
