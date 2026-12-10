package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// checkViolation is PostgreSQL's error code for a failed CHECK.
const checkViolation = "23514"

var discard = slog.New(slog.DiscardHandler)

// migratedConn returns a connection to a new database with every migration
// applied, closed when the test ends.
func migratedConn(t *testing.T) *pgx.Conn {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), postgrestest.Migrated(t))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// The first run applies the files and creates the workflow tables, given
// the password apart from the address, and logs each; the second has
// nothing to do and leaves the workflow tables' version as it is.
// Afterwards DBOS opens the workflow tables without migrating them.
func TestMigrate(t *testing.T) {
	url := postgrestest.Empty(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	var out bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&out, nil))
	versions := make([]int64, 2)
	for i := range versions {
		require.NoError(t, Migrate(t.Context(), databaseSettings(url), logger))
		versions[i] = workflowTablesVersion(t, conn)
	}

	assert.Equal(t, versions[0], versions[1], "the second run changed the workflow tables' version")
	logs := out.String()
	assert.Contains(t, logs, `msg="applied migration" file=00002_create_users.sql`)
	assert.Contains(t, logs, `msg="database up to date"`)
	assert.Contains(t, logs, `msg="workflow tables up to date"`)
	requireWorkflowTables(t, url)

	var users int64
	err = conn.QueryRow(t.Context(), "SELECT count(*) FROM users").Scan(&users)
	require.NoError(t, err)
	assert.Equal(t, int64(0), users)
}

// A database migrated before amplop used DBOS, e.g. a running install
// upgrading, gets the workflow tables from its next [Migrate].
func TestMigrateUpgrade(t *testing.T) {
	// Given a database with amplop's tables but no workflow tables.
	url := postgrestest.Empty(t)
	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	defer db.Close()
	provider, err := newProvider(db)
	require.NoError(t, err)
	_, err = provider.Up(t.Context())
	require.NoError(t, err)
	err = openWorkflowTables(t.Context(), url)
	require.ErrorContains(t, err, "is at schema version 0")

	// When it migrates.
	err = Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)

	// Then DBOS opens it.
	requireWorkflowTables(t, url)
}

// Two migrations at once, e.g. two deploys, must not apply anything twice:
// the second waits for the first, then finds nothing to do. Goose's version
// table must exist first: creating it, Goose retries after a clash, which
// alone spaces out the runs.
func TestMigrateConcurrent(t *testing.T) {
	// Given Goose's version table, no workflow tables, and two migrations
	// waiting on one start signal.
	url := postgrestest.MigratedTo(t, 0)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	_, err = conn.Exec(t.Context(), "DROP SCHEMA dbos CASCADE")
	require.NoError(t, err)

	var wg sync.WaitGroup
	start := make(chan struct{})
	errs := make([]error, 2)
	for i := range errs {
		wg.Go(func() {
			<-start
			errs[i] = Migrate(t.Context(), databaseSettings(url), discard)
		})
	}

	// When they start together. Each saves its own error: require must not
	// run outside the test's goroutine.
	close(start)
	wg.Wait()

	// Then both succeed; a file applied twice would fail on its CREATE.
	require.NoError(t, errors.Join(errs...))
	requireWorkflowTables(t, url)
}

// A database whose workflow tables are newer than the linked SDK needs,
// e.g. after a rollback to an older release, migrates without an error and
// keeps its version.
func TestMigrateNewerWorkflowTables(t *testing.T) {
	// Given workflow tables at a version past the SDK's.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	_, err = conn.Exec(t.Context(), "UPDATE dbos.dbos_migrations SET version = version + 1000")
	require.NoError(t, err)
	newer := workflowTablesVersion(t, conn)

	// When it migrates.
	err = Migrate(t.Context(), databaseSettings(url), discard)

	// Then nothing fails and the version stays.
	require.NoError(t, err)
	assert.Equal(t, newer, workflowTablesVersion(t, conn))
}

// workflowTablesVersion returns the version DBOS recorded for its tables
// on conn's database.
func workflowTablesVersion(t *testing.T, conn *pgx.Conn) int64 {
	t.Helper()
	var version int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT version FROM dbos.dbos_migrations").Scan(&version))
	return version
}

// requireWorkflowTables checks that DBOS opens the workflow tables at url
// without migrating them, as a process that is not the release migration
// does.
func requireWorkflowTables(t *testing.T, url string) {
	t.Helper()
	require.NoError(t, openWorkflowTables(t.Context(), url))
}

// openWorkflowTables opens DBOS on a pool on url without migrating, then
// closes both. It returns the pool's or DBOS's error, e.g. for tables that
// are missing or too old.
func openWorkflowTables(ctx context.Context, url string) error {
	pool, err := Open(ctx, databaseSettings(url), "amplop test")
	if err != nil {
		return err
	}
	defer pool.Close()

	dbosCtx, err := dbos.NewContext(ctx, dbos.Config{
		AppName:        "amplop",
		SystemDBPool:   pool,
		Logger:         discard,
		SkipMigrations: true,
	})
	if err != nil {
		return err
	}
	return dbos.Shutdown(dbosCtx, time.Second)
}

// Every Down section works: undoing all migrations removes the tables,
// and the files apply again afterwards.
func TestMigrateDown(t *testing.T) {
	url := postgrestest.Migrated(t)
	provider := gooseProvider(t, url)
	_, err := provider.DownTo(t.Context(), 0)
	require.NoError(t, err)

	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	var tables int
	err = conn.QueryRow(t.Context(), "SELECT count(*) FROM pg_tables WHERE schemaname = 'public' AND tablename <> 'goose_db_version'").Scan(&tables)
	require.NoError(t, err)
	assert.Equal(t, 0, tables)

	_, err = provider.Up(t.Context())
	require.NoError(t, err)
}

// No time column of amplop's has a default: every insert passes the time
// of the clock amplop counts by, which a database default would replace
// with the database's own.
func TestMigrateNoTimeDefaults(t *testing.T) {
	conn := migratedConn(t)

	rows, err := conn.Query(t.Context(), `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema = 'public' AND data_type = 'timestamp with time zone' AND column_default IS NOT NULL
		ORDER BY 1`)
	require.NoError(t, err)
	defaults, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)

	assert.Empty(t, defaults, "a time column has a default: drop it, and insert the time the feature is given")
}

// gooseProvider returns a Goose provider for the database at url, e.g. to
// undo its migrations.
func gooseProvider(t *testing.T, url string) *goose.Provider {
	t.Helper()

	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	provider, err := newProvider(db)
	require.NoError(t, err)
	return provider
}
