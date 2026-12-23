package identitystore

import (
	"crypto/sha256"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

// The code step waits for another transaction that holds the member's row,
// and then decides from what that one left: a challenge that is gone ends
// it, and a backup code used meanwhile is no longer one of the member's, so
// one code signs in once, whatever the challenge.
func TestCompleteSignInWaitsForMember(t *testing.T) {
	const usedCode, unusedCode = "hash of the used code", "hash of the unused code"
	stopped := errors.New("sign-in stopped by the test")
	for _, c := range []struct {
		name, meanwhile string
		want            error
		// codes are the hashes of the backup codes update is handed, nil when
		// it is never called.
		codes []string
	}{
		{"challenge gone", "DELETE FROM sign_in_challenges WHERE user_id = $1", session.ErrNotFound, nil},
		{"backup code used", "DELETE FROM totp_backup_codes WHERE user_id = $1 AND code_hash = '" + usedCode + "'", stopped, []string{unusedCode}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a member with a challenge and two backup codes, whose row
			// a side transaction holds.
			f := newMemberAccounts(t)
			challenge := sha256.Sum256([]byte("the member's challenge"))
			for _, row := range []struct {
				sql  string
				args []any
			}{
				{"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id) VALUES ($1, '1', 'ciphertext', $2, $2, gen_random_uuid())", []any{f.member, fixtureTime}},
				{"INSERT INTO totp_backup_codes (user_id, code_hash) VALUES ($1, $2), ($1, $3)", []any{f.member, usedCode, unusedCode}},
				{"INSERT INTO sign_in_challenges (token_hash, user_id, expires_at) VALUES ($1, $2, $3)", []any{challenge[:], f.member, fixtureTime}},
			} {
				_, err := f.conn.Exec(t.Context(), row.sql, row.args...)
				require.NoError(t, err, row.sql)
			}
			holder, err := f.conn.Begin(t.Context())
			require.NoError(t, err)
			defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
			_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE id = $1 FOR UPDATE", f.member)
			require.NoError(t, err)

			// When the code step runs, and the holder commits its change.
			var codes []string
			completed := postgrestest.Blocked(t, f.db.pool, func() error {
				return f.db.CompleteSignIn(t.Context(), memberid.From(f.member), challenge, func(state session.CodeSignInState) (session.CodeSignInChange, error) {
					for _, code := range state.BackupCodes {
						codes = append(codes, code.Hash.Reveal())
					}
					return session.CodeSignInChange{}, stopped
				})
			}, "the code step did not wait for the member's row")
			_, err = holder.Exec(t.Context(), c.meanwhile, f.member)
			require.NoError(t, err)
			require.NoError(t, holder.Commit(t.Context()))

			// Then it saw the member as the holder left them.
			require.ErrorIs(t, postgrestest.Receive(t, completed, "the code step did not end"), c.want)
			assert.Equal(t, c.codes, codes)
		})
	}
}
