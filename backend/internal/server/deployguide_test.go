package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/testkit/deployguide"
)

// The operator's guide frees the name of a copy whose machine is gone, here
// worker-2, by ending the session that holds the name's lock, and no other.
func TestDeployGuideFreesName(t *testing.T) {
	// Given a copy's lock on the name, a lock on the same name in another
	// database, and locks that only look like it in pg_locks.
	const key = nameLockPrefix + "worker-2"
	url := postgrestest.Empty(t)
	for _, database := range []string{url, postgrestest.Empty(t)} {
		lock, err := postgres.HoldLock(t.Context(), databaseSettings(database), "amplop name-lock worker-2", key)
		require.NoError(t, err)
		t.Cleanup(lock.Release)
	}
	for _, lock := range []string{
		"SELECT pg_advisory_lock(key # 1) FROM hashtextextended($1, 0) AS key",
		"SELECT pg_advisory_lock(key # (1::bigint << 32)) FROM hashtextextended($1, 0) AS key",
		// The same two halves, as a lock of two numbers.
		"SELECT pg_advisory_lock((key >> 32)::integer, ((key << 32) >> 32)::integer) FROM hashtextextended($1, 0) AS key",
	} {
		_, err := connect(t, url).Exec(t.Context(), lock, key)
		require.NoError(t, err)
	}
	operator := connect(t, url)

	// When
	rows, err := operator.Query(t.Context(), deployguide.Statement(t, "'amplop.worker-name:"))
	require.NoError(t, err)
	ended, err := pgx.CollectRows(rows, pgx.RowTo[bool])

	// Then it ended one session, and a new copy can take the name.
	require.NoError(t, err)
	require.Equal(t, []bool{true}, ended)
	require.Eventually(t, func() bool {
		lock, err := postgres.HoldLock(t.Context(), databaseSettings(url), "amplop name-lock worker-2", key)
		if errors.Is(err, postgres.ErrLockHeld) {
			return false // PostgreSQL still ends the session.
		}
		if assert.NoError(t, err) {
			lock.Release()
		}
		return true
	}, 30*time.Second, 10*time.Millisecond)
}

// connect opens a session on the database at url, closed when the test ends.
func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}
