package dbos

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/registration"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
)

// expiredRows answers DeleteExpired with batches, one per call, then with
// an empty batch. It counts its calls.
type expiredRows struct {
	batches []int
	more    bool // every batch reports more, e.g. rows that never run out
	err     error
	calls   int
}

func (e *expiredRows) DeleteExpired(context.Context) (int, bool, error) {
	e.calls++
	if e.err != nil {
		return 0, false, e.err
	}
	if e.calls > len(e.batches) {
		return 0, e.more, nil
	}
	return e.batches[e.calls-1], e.calls < len(e.batches) || e.more, nil
}

// cleanupWorker launches a worker on url calling services, with its
// schedules paused so only [triggerCleanup] runs a cleanup, shuts it down
// when the test ends, and returns it.
func cleanupWorker(t *testing.T, url string, services Services) *dbosutil.Worker {
	t.Helper()

	// A run firing on its own during a test would race with triggerCleanup.
	worker, err := dbosutil.NewWorker(url, "worker", dbosutil.Settings{QueuePoll: time.Second, PauseSchedules: true}, discard)
	require.NoError(t, err)
	require.NoError(t, Register(worker, services, DefaultJobs(), discard))
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// triggerCleanup runs the schedule of the cleanup name now and returns how
// many rows it deleted, and its error.
func triggerCleanup(t *testing.T, worker *dbosutil.Worker, name string) (int, error) {
	t.Helper()

	handle, err := dbos.TriggerSchedule[int](worker.Context(), "amplop.cleanup."+name)
	require.NoError(t, err)
	return handle.GetResult(dbos.WithHandleTimeout(wait))
}

// With the features' real cleanups, a run deletes links of every kind that
// expired an hour or more ago, and password reset attempts no limit has
// counted for an hour or more, and keeps the rest, including ones within
// that hour; running again deletes nothing more.
func TestCleanupLinks(t *testing.T) {
	// Given links of both kinds that expired an hour or more ago, less than
	// an hour ago, and not yet.
	url := postgrestest.Migrated(t)
	pool, err := postgres.Open(t.Context(), url, "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	db := identitystore.New(pool, nil)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })

	now := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	for _, sql := range []string{
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ('member@example.org', 'unused', 'member', now())",
		`INSERT INTO email_verification_links (token_hash, user_id, email, created_at, expires_at)
		SELECT decode(hash, 'hex'), (SELECT id FROM users), 'member@example.org', expires_at - interval '24 hours', expires_at
		FROM (VALUES ('01', $1::timestamptz - interval '1 hour'), ('02', $1 - interval '2 hours'), ('03', $1 - interval '59 minutes'), ('06', $1 + interval '1 second')) AS v(hash, expires_at)`,
		`INSERT INTO registration_links (token_hash, email, created_at, expires_at)
		SELECT decode(hash, 'hex'), 'visitor@example.org', expires_at - interval '24 hours', expires_at
		FROM (VALUES ('04', $1::timestamptz - interval '1 hour'), ('05', $1 - interval '30 minutes')) AS v(hash, expires_at)`,
		`INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at)
		SELECT decode(hash, 'hex'), (SELECT id FROM users), 'member@example.org', expires_at - interval '1 hour', expires_at
		FROM (VALUES ('07', $1::timestamptz - interval '1 hour'), ('08', $1 - interval '59 minutes')) AS v(hash, expires_at)`,
		`INSERT INTO password_reset_attempts (client_prefix, created_at)
		VALUES ('old', $1::timestamptz - interval '25 hours'), ('within the hour', $1 - interval '24 hours 59 minutes')`,
	} {
		args := []any{now}
		if !strings.Contains(sql, "$1") {
			args = nil
		}
		_, err = conn.Exec(t.Context(), sql, args...)
		require.NoError(t, err)
	}

	clock := func() time.Time { return now }
	worker := cleanupWorker(t, url, Services{
		EmailVerificationCleanup:    emailverification.NewCleanup(db, clock),
		RegistrationCleanup:         registration.NewCleanup(db, clock),
		PasswordResetCleanup:        passwordreset.NewCleanup(db, clock),
		PasswordResetAttemptCleanup: passwordreset.NewAttemptCleanup(db, clock),
	})

	// When each cleanup runs twice.
	runEach := func() map[string]int {
		deleted := map[string]int{}
		for _, name := range []string{"email-verification-links", "registration-links", "password-reset-links", "password-reset-attempts"} {
			n, err := triggerCleanup(t, worker, name)
			require.NoError(t, err)
			deleted[name] = n
		}
		return deleted
	}
	first := runEach()
	second := runEach()

	// Then the first deletes the links past the grace and the second
	// nothing.
	assert.Equal(t, map[string]int{
		"email-verification-links": 2, "registration-links": 1,
		"password-reset-links": 1, "password-reset-attempts": 1,
	}, first)
	assert.Equal(t, map[string]int{
		"email-verification-links": 0, "registration-links": 0,
		"password-reset-links": 0, "password-reset-attempts": 0,
	}, second)
	rows, err := conn.Query(t.Context(), `SELECT encode(token_hash, 'hex') FROM email_verification_links
		UNION ALL SELECT encode(token_hash, 'hex') FROM registration_links
		UNION ALL SELECT encode(token_hash, 'hex') FROM password_reset_links
		UNION ALL SELECT client_prefix FROM password_reset_attempts ORDER BY 1`)
	require.NoError(t, err)
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{"03", "05", "06", "08", "within the hour"}, left)
}

// The cleanup deletes connect states that expired an hour or more ago.
func TestCleanupConnectStates(t *testing.T) {
	// Given states that expired an hour or more ago, less than an hour ago,
	// and not yet.
	url := postgrestest.Migrated(t)
	pool, err := postgres.Open(t.Context(), url, "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	db := mailstore.New(pool, nil)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })

	now := time.Date(2026, 11, 6, 12, 0, 0, 0, time.UTC)
	for _, sql := range []string{
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ('member@example.org', 'unused', 'member', now())",
		"INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at) SELECT '\\x01', id, now(), now(), now() + interval '1 day' FROM users",
		`INSERT INTO connect_states (state_hash, user_id, session_id, code_verifier, created_at, expires_at)
		SELECT decode(hash, 'hex'), s.user_id, s.id, 'verifier', v.expires_at - interval '10 minutes', v.expires_at FROM sessions s,
		(VALUES ('01', $1::timestamptz - interval '1 hour'), ('02', $1 - interval '59 minutes'), ('03', $1 + interval '1 second')) AS v(hash, expires_at)`,
	} {
		args := []any{now}
		if !strings.Contains(sql, "$1") {
			args = nil
		}
		_, err = conn.Exec(t.Context(), sql, args...)
		require.NoError(t, err)
	}
	worker := cleanupWorker(t, url, Services{ConnectStateCleanup: connectedaccount.NewStateCleanup(db, func() time.Time { return now })})

	// When the cleanup runs.
	deleted, err := triggerCleanup(t, worker, "connect-states")
	require.NoError(t, err)

	// Then only the state past the grace is gone.
	assert.Equal(t, 1, deleted)
	rows, err := conn.Query(t.Context(), "SELECT encode(state_hash, 'hex') FROM connect_states ORDER BY 1")
	require.NoError(t, err)
	left, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{"02", "03"}, left)
}

// The cleanup sweeps content no part names.
func TestCleanupUnusedContent(t *testing.T) {
	unused := &expiredRows{batches: []int{2}}
	worker := cleanupWorker(t, postgrestest.Migrated(t), Services{MessageContentCleanup: unused})

	deleted, err := triggerCleanup(t, worker, "unused-message-content")
	require.NoError(t, err)

	assert.Equal(t, 2, deleted)
}
