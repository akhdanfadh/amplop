package identitystore

import (
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

// Two finishes of one enrollment, as two tabs of one session send them: the
// second waits for the first, which replaced every session of the member
// with its new one, so it changes nothing and one session is left. Each has
// a session of its own here: with one for both, the second would wait for
// that session's row and find it gone, also without the member's lock.
func TestFinishTOTPParallel(t *testing.T) {
	// Given a member's enrollment, and a finish of it from one of their two
	// sessions, held once it was accepted.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, gen_random_uuid())", f.member, fixtureTime)
	require.NoError(t, err)
	first, second, replacement := sessionOf("first"), sessionOf("second"), sessionOf("replacement")
	insertSession(t, f.db.pool, memberid.From(f.member), first)
	insertSession(t, f.db.pool, memberid.From(f.member), second)
	change := func(state session.EnrollmentState, next session.State) session.EnrollmentChange {
		factor := *state.Factor
		factor.ConfirmedAt = &fixtureTime
		return session.EnrollmentChange{Factor: factor, Session: next}
	}
	finish := postgrestest.HoldInCallback(t, f.conn, func(pause func() error) error {
		return f.db.FinishTOTP(t.Context(), memberid.From(f.member), first.TokenHash, func(state session.EnrollmentState) (session.EnrollmentChange, error) {
			return change(state, replacement), pause()
		})
	})

	// When the other session finishes it too.
	accepted := false
	other := postgrestest.Blocked(t, f.db.pool, func() error {
		return f.db.FinishTOTP(t.Context(), memberid.From(f.member), second.TokenHash, func(state session.EnrollmentState) (session.EnrollmentChange, error) {
			accepted = true
			return change(state, sessionOf("second replacement")), nil
		})
	}, "the second finish did not wait for the first")
	require.NoError(t, finish())

	// Then it finds its session gone.
	require.ErrorIs(t, postgrestest.Receive(t, other, "the second finish did not end"), session.ErrNotFound)
	assert.False(t, accepted)
	var hashes [][]byte
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT array_agg(token_hash) FROM transient.sessions WHERE user_id = $1", f.member).Scan(&hashes))
	assert.Equal(t, [][]byte{replacement.TokenHash[:]}, hashes)
}

// Ending a session by its ID beside that session's finish waits for the
// finish, whose new session replaced it, and then finds nothing to end: a
// session whose ending was answered is never given a new one.
func TestFinishTOTPHoldsSession(t *testing.T) {
	// Given a member's enrollment, and a finish of it held once it was
	// accepted.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, gen_random_uuid())", f.member, fixtureTime)
	require.NoError(t, err)
	current, replacement := sessionOf("current"), sessionOf("replacement")
	insertSession(t, f.db.pool, memberid.From(f.member), current)
	var id uuid.UUID
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT id FROM transient.sessions WHERE token_hash = $1", current.TokenHash[:]).Scan(&id))
	finish := postgrestest.HoldInCallback(t, f.conn, func(pause func() error) error {
		return f.db.FinishTOTP(t.Context(), memberid.From(f.member), current.TokenHash, func(state session.EnrollmentState) (session.EnrollmentChange, error) {
			factor := *state.Factor
			factor.ConfirmedAt = &fixtureTime
			return session.EnrollmentChange{Factor: factor, Session: replacement}, pause()
		})
	})

	// When the finishing session is ended by its ID.
	ended := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.DeleteUserSession(t.Context(), memberid.From(f.member), id)
		return err
	}, "ending the session did not wait for its finish")
	require.NoError(t, finish())

	// Then it finds the session gone, and the replacement is left.
	require.ErrorIs(t, postgrestest.Receive(t, ended, "ending the session did not end"), session.ErrNotFound)
	var hashes [][]byte
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT array_agg(token_hash) FROM transient.sessions WHERE user_id = $1", f.member).Scan(&hashes))
	assert.Equal(t, [][]byte{replacement.TokenHash[:]}, hashes)
}
