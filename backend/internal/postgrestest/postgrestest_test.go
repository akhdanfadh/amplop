package postgrestest_test

import (
	"context"
	"database/sql"
	"os"
	"testing"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/postgrestest"
	"amplop/internal/repository/postgres"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Migrations{Up: postgres.Migrate, DownTo: downTo})
}

// downTo undoes migrations from the files on disk, as repository/postgres's
// tests do from the embedded ones.
func downTo(ctx context.Context, url string, version int64) error {
	db, err := sql.Open("pgx", url)
	if err != nil {
		return err
	}
	defer db.Close()
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("../repository/postgres/migrations"))
	if err != nil {
		return err
	}
	_, err = provider.DownTo(ctx, version)
	return err
}

// The template stays closed to connections: PostgreSQL refuses to copy a
// template another session is connected to, so one would fail every copy.
func TestMainClosesTemplate(t *testing.T) {
	conn := connect(t, postgrestest.Empty(t))

	var allowed bool
	err := conn.QueryRow(t.Context(), "SELECT datallowconn FROM pg_database WHERE datname = $1", postgrestest.TemplateName).Scan(&allowed)

	require.NoError(t, err)
	assert.False(t, allowed)
}

// A migrated database has amplop's tables and the workflow tables, and
// each test's database is its own.
func TestMigrated(t *testing.T) {
	first, second := connect(t, postgrestest.Migrated(t)), connect(t, postgrestest.Migrated(t))

	_, err := first.Exec(t.Context(), "INSERT INTO users (email, password_hash, role) VALUES ('alex@example.com', 'hash', 'member')")

	require.NoError(t, err)
	assert.Equal(t, int64(1), count(t, first, "SELECT count(*) FROM users"))
	assert.Equal(t, int64(0), count(t, second, "SELECT count(*) FROM users"))
	assert.Equal(t, int64(0), count(t, second, "SELECT count(*) FROM dbos.workflow_status"))
}

// An empty database has no tables.
func TestEmpty(t *testing.T) {
	conn := connect(t, postgrestest.Empty(t))

	tables := count(t, conn, "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')")

	assert.Equal(t, int64(0), tables)
}

// A database migrated to a version has that version's tables and no later
// ones: migration 2 creates users, and 3 sessions.
func TestMigratedTo(t *testing.T) {
	conn := connect(t, postgrestest.MigratedTo(t, 2))

	var version int64
	err := conn.QueryRow(t.Context(), "SELECT max(version_id) FROM goose_db_version").Scan(&version)

	require.NoError(t, err)
	assert.Equal(t, int64(2), version)
	assert.Equal(t, int64(1), count(t, conn, "SELECT count(*) FROM pg_tables WHERE tablename = 'users'"))
	assert.Equal(t, int64(0), count(t, conn, "SELECT count(*) FROM pg_tables WHERE tablename = 'sessions'"))
}

// A test's database is dropped when the test ends, even with a connection
// still open.
func TestMigratedDropped(t *testing.T) {
	// Given a subtest whose database still has a connection open, closed
	// only after the outer test, when the subtest has ended.
	var name string
	parent := t
	t.Run("holder", func(t *testing.T) {
		held, err := pgx.Connect(t.Context(), postgrestest.Migrated(t))
		require.NoError(t, err)
		parent.Cleanup(func() { held.Close(context.Background()) })
		require.NoError(t, held.QueryRow(t.Context(), "SELECT current_database()").Scan(&name))
	})

	// Then its database is gone.
	conn := connect(t, postgrestest.Migrated(t))
	left := count(t, conn, "SELECT count(*) FROM pg_database WHERE datname = '"+name+"'")

	assert.Equal(t, int64(0), left)
}

// connect opens a connection to url, closed when the test ends.
func connect(t *testing.T, url string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// count runs query, which returns one number, on conn.
func count(t *testing.T, conn *pgx.Conn, query string) int64 {
	t.Helper()
	var n int64
	require.NoError(t, conn.QueryRow(t.Context(), query).Scan(&n))
	return n
}
