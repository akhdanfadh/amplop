package identitystore

import (
	"context"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
)

// Each cleanup of session's tables deletes the rows that ended at or before
// its cutoff, at most limit at a time, and leaves a row another
// transaction holds for a later call.
func TestSessionCleanups(t *testing.T) {
	for _, c := range []struct {
		name string
		// insert saves a row named $1 that ended at $2, hold locks the row
		// named $1, and names reads the names of the rows left.
		insert, hold, names string
		delete              func(ctx context.Context, db *DB, cutoff time.Time, limit int) (int, error)
	}{
		{
			name:   "sign-in attempts",
			insert: "INSERT INTO sign_in_attempts (client_prefix, created_at) VALUES ($1, $2)",
			hold:   "SELECT 1 FROM sign_in_attempts WHERE client_prefix = $1 FOR UPDATE",
			names:  "SELECT client_prefix FROM sign_in_attempts",
			delete: func(ctx context.Context, db *DB, cutoff time.Time, limit int) (int, error) {
				return db.DeleteOldSignInAttempts(ctx, cutoff, limit)
			},
		},
		{
			name: "sessions past their expiry",
			insert: `INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at)
				SELECT $1::text::bytea, id, $2, $2, $2 FROM users WHERE role = 'member'`,
			hold:  "SELECT 1 FROM sessions WHERE token_hash = $1::text::bytea FOR UPDATE",
			names: "SELECT convert_from(token_hash, 'UTF8') FROM sessions",
			delete: func(ctx context.Context, db *DB, cutoff time.Time, limit int) (int, error) {
				return db.DeleteExpiredSessions(ctx, session.Expiry{ExpiresBy: cutoff, LastUsedBy: cutoff.AddDate(-1, 0, 0)}, limit)
			},
		},
		{
			name: "sessions nobody uses",
			insert: `INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at)
				SELECT $1::text::bytea, id, $2, $2, $2::timestamptz + interval '1 year' FROM users WHERE role = 'member'`,
			hold:  "SELECT 1 FROM sessions WHERE token_hash = $1::text::bytea FOR UPDATE",
			names: "SELECT convert_from(token_hash, 'UTF8') FROM sessions",
			delete: func(ctx context.Context, db *DB, cutoff time.Time, limit int) (int, error) {
				return db.DeleteExpiredSessions(ctx, session.Expiry{ExpiresBy: cutoff, LastUsedBy: cutoff}, limit)
			},
		},
		{
			name: "sign-in challenges",
			insert: `INSERT INTO sign_in_challenges (token_hash, user_id, expires_at)
				SELECT $1::text::bytea, id, $2 FROM users WHERE role = 'member'`,
			hold:  "SELECT 1 FROM sign_in_challenges WHERE token_hash = $1::text::bytea FOR UPDATE",
			names: "SELECT convert_from(token_hash, 'UTF8') FROM sign_in_challenges",
			delete: func(ctx context.Context, db *DB, cutoff time.Time, limit int) (int, error) {
				return db.DeleteExpiredChallenges(ctx, cutoff, limit)
			},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given rows that ended at, before, and after the cutoff, one of
			// them held by another transaction.
			f := newMemberAccounts(t)
			cutoff := fixtureTime
			for name, endedAt := range map[string]time.Time{
				"at": cutoff, "before": cutoff.Add(-time.Hour), "held": cutoff.Add(-2 * time.Hour), "after": cutoff.Add(time.Second),
			} {
				_, err := f.conn.Exec(t.Context(), c.insert, name, endedAt)
				require.NoError(t, err)
			}
			left := func() []string {
				rows, err := f.db.pool.Query(t.Context(), c.names)
				require.NoError(t, err)
				names, err := pgx.CollectRows(rows, pgx.RowTo[string])
				require.NoError(t, err)
				return names
			}
			holder, err := f.conn.Begin(t.Context())
			require.NoError(t, err)
			defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after the test's own rollback it reports the transaction closed.
			_, err = holder.Exec(t.Context(), c.hold, "held")
			require.NoError(t, err)

			// When the cleanup runs one row at a time, until it deletes none.
			var batches []int
			for range 3 {
				var deleted int
				err := postgrestest.NotBlocked(t, f.db.pool, func() (err error) {
					deleted, err = c.delete(t.Context(), f.db, cutoff, 1)
					return err
				}, "the cleanup waited for the held row")
				require.NoError(t, err)
				batches = append(batches, deleted)
			}

			// Then the two free rows that ended go, the held and the later one
			// stay, and the held one goes once released.
			assert.Equal(t, []int{1, 1, 0}, batches)
			assert.ElementsMatch(t, []string{"held", "after"}, left())
			require.NoError(t, holder.Rollback(t.Context()))
			// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
			deleted, err := c.delete(t.Context(), f.db, cutoff, math.MaxInt)
			require.NoError(t, err)
			assert.Equal(t, 1, deleted)
			assert.Equal(t, []string{"after"}, left())
		})
	}
}
