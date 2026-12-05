package mailstore

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{Up: postgres.Migrate})
}

// checkViolation is PostgreSQL's error code for a failed CHECK.
const checkViolation = "23514"

// missingUserID is the ID of no user: IDs start at 1.
const missingUserID int64 = -1

// migratedConn returns a connection to a new database with every migration
// applied, closed when the test ends.
func migratedConn(t *testing.T) *pgx.Conn {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), postgrestest.Migrated(t))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// setupStorage returns a [DB] on a new migrated database, with no job
// client, and a connection to the same database for checks. Both close
// when the test ends.
func setupStorage(t *testing.T) (*DB, *pgx.Conn) {
	t.Helper()

	conn := migratedConn(t)
	pool, err := postgres.Open(t.Context(), conn.Config().ConnString(), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return New(pool, nil), conn
}
