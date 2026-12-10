package mailjobs

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/provider/google"
	"amplop/internal/util/microtime"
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

// The cleanup deletes connect states that expired an hour or more ago.
func TestCleanupConnectStates(t *testing.T) {
	// Given states that expired an hour or more ago, less than an hour ago,
	// and not yet.
	url := postgrestest.Migrated(t)
	pool, err := postgres.Open(t.Context(), databaseSettings(url), "amplop test")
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
	accounts := connectedaccount.New(db, nil, google.New(google.Settings{}, microtime.Now), func() time.Time { return now })
	worker := cleanupWorker(t, url, Services{Accounts: accounts})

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

// cleanupWorker launches a worker on url calling services, with its
// schedules paused so only [triggerCleanup] runs a cleanup, shuts it down
// when the test ends, and returns it.
func cleanupWorker(t *testing.T, url string, services Services) *dbosutil.Worker {
	t.Helper()

	// A run firing on its own during a test would race with triggerCleanup.
	worker, err := dbosutil.NewWorker(databaseSettings(url), "amplop test", "worker", dbosutil.Settings{QueuePoll: time.Second, PauseSchedules: true}, discard)
	require.NoError(t, err)
	require.NoError(t, Register(worker, services, DefaultWaits(), discard))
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
