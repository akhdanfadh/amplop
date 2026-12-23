package identitystore

import (
	"errors"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

func totpAttemptUser(t *testing.T, conn *pgx.Conn, email string) int64 {
	t.Helper()
	var id int64
	err := conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'unused', 'member', now()) RETURNING id", email).Scan(&id)
	require.NoError(t, err)
	require.Positive(t, id)
	return id
}

// Code attempts reserved at once count one after the other, so together
// they cannot pass a limit that each one alone still fits.
func TestReserveTOTPAttemptParallel(t *testing.T) {
	// Given a member with no attempt, and a reservation held once it counted
	// none.
	f := newMemberAccounts(t)
	full := errors.New("limit reached")
	reserve := func(check func(earlier []time.Time) error) error {
		_, err := f.db.ReserveTOTPAttempt(t.Context(), memberid.From(f.member), fixtureTime, fixtureTime.Add(-time.Hour), check)
		return err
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
	var saved int
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts WHERE user_id = $1", f.member).Scan(&saved))
	assert.Equal(t, 1, saved)
}

func TestTOTPAttemptsSuccessExpiry(t *testing.T) {
	db, conn := setupStorage(t)
	alice := totpAttemptUser(t, conn, "alice@example.com")
	bob := totpAttemptUser(t, conn, "bob@example.com")
	now := time.Date(2026, time.October, 29, 12, 0, 0, 0, time.UTC)
	limiter := totp.NewThrottle(db, func() time.Time { return now }, slog.New(slog.DiscardHandler))
	aliceID, err := limiter.Begin(t.Context(), memberid.From(alice))
	require.NoError(t, err)
	require.Positive(t, aliceID)
	bobID, err := limiter.Begin(t.Context(), memberid.From(bob))
	require.NoError(t, err)
	require.Positive(t, bobID)
	require.NoError(t, limiter.Succeed(t.Context(), aliceID))
	require.NoError(t, limiter.Succeed(t.Context(), aliceID))
	var present bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT EXISTS (SELECT 1 FROM totp_attempts WHERE id = $1 AND user_id = $2)", bobID, bob).Scan(&present))
	assert.True(t, present, "success must not remove another user's attempt")
	aliceID, err = limiter.Begin(t.Context(), memberid.From(alice))
	require.NoError(t, err)
	require.Positive(t, aliceID)
	now = now.Add(24 * time.Hour)
	_, err = limiter.Begin(t.Context(), memberid.From(alice))
	require.NoError(t, err)
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts WHERE user_id = $1", alice).Scan(&count))
	assert.Equal(t, 1, count, "the new reservation replaces expired rows at the exact cutoff")
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts WHERE user_id = $1", bob).Scan(&count))
	assert.Equal(t, 1, count, "cleanup is scoped to the user whose reservation is locked")
	require.NoError(t, limiter.Succeed(t.Context(), aliceID), "cleanup may have already removed a successful attempt")
}

func TestTOTPAttemptsRollback(t *testing.T) {
	db, conn := setupStorage(t)
	userID := totpAttemptUser(t, conn, "alice@example.com")
	now := time.Date(2026, time.October, 29, 12, 0, 0, 0, time.UTC)
	_, err := conn.Exec(t.Context(), "INSERT INTO totp_attempts (user_id, created_at) VALUES ($1, $2)", userID, now.Add(-48*time.Hour))
	require.NoError(t, err)
	rejected := errors.New("reservation rejected")
	id, err := db.ReserveTOTPAttempt(t.Context(), memberid.From(userID), now, now.Add(-24*time.Hour), func(rows []time.Time) error {
		assert.Empty(t, rows, "cleanup precedes the check, which sees only earlier attempts")
		return rejected
	})
	require.ErrorIs(t, err, rejected)
	assert.Zero(t, id)
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts WHERE user_id = $1 AND created_at = $2", userID, now.Add(-48*time.Hour)).Scan(&count))
	assert.Equal(t, 1, count, "rejection rolls back cleanup too")
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts WHERE user_id = $1", userID).Scan(&count))
	assert.Equal(t, 1, count, "the rejected reservation must not survive")
}

func TestTOTPAttemptsUnknownUser(t *testing.T) {
	db, _ := setupStorage(t)
	id, err := db.ReserveTOTPAttempt(t.Context(), memberid.From(123), microtime.Now(), microtime.Now().Add(-24*time.Hour), func([]time.Time) error {
		t.Fatal("missing users must not reach the check")
		return nil
	})
	require.ErrorIs(t, err, account.ErrUserNotFound)
	assert.Zero(t, id)
}

func TestTOTPAttemptsCommitFailure(t *testing.T) {
	db, conn := setupStorage(t)
	userID := totpAttemptUser(t, conn, "alice@example.com")
	_, err := conn.Exec(t.Context(), `
  CREATE FUNCTION reject_totp_attempt() RETURNS trigger LANGUAGE plpgsql AS
  $$ BEGIN RAISE EXCEPTION 'forced attempt failure'; END $$;
  CREATE CONSTRAINT TRIGGER reject_totp_attempt AFTER INSERT ON totp_attempts
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_totp_attempt();`)
	require.NoError(t, err)
	limiter := totp.NewThrottle(db, microtime.Now, slog.New(slog.DiscardHandler))
	id, err := limiter.Begin(t.Context(), memberid.From(userID))
	require.ErrorContains(t, err, "forced attempt failure")
	assert.Zero(t, id)
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts").Scan(&count))
	assert.Zero(t, count)
}

func TestTOTPAttemptsMigrationDown(t *testing.T) {
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	err = postgres.DownTo(t.Context(), databaseSettings(url), 5)
	require.NoError(t, err)
	var present bool
	const exists = "SELECT to_regclass('public.totp_attempts') IS NOT NULL"
	require.NoError(t, conn.QueryRow(t.Context(), exists).Scan(&present))
	assert.False(t, present)
	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)
	require.NoError(t, conn.QueryRow(t.Context(), exists).Scan(&present))
	assert.True(t, present)
}
