package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strings"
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

// PostgreSQL's error codes for a failed CHECK and for a key that is taken.
const (
	checkViolation  = "23514"
	uniqueViolation = "23505"
)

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
		require.NoError(t, Migrate(t.Context(), databaseSettings(url), nil, logger))
		versions[i] = workflowTablesVersion(t, conn)
	}

	assert.Equal(t, versions[0], versions[1], "the second run changed the workflow tables' version")
	logs := out.String()
	assert.Contains(t, logs, `msg="applied migration" file=00002_create_accounts.sql`)
	assert.Contains(t, logs, `msg="database up to date"`)
	assert.Contains(t, logs, `msg="workflow tables up to date"`)
	requireWorkflowTables(t, url)

	var users int64
	err = conn.QueryRow(t.Context(), "SELECT count(*) FROM users").Scan(&users)
	require.NoError(t, err)
	assert.Equal(t, int64(0), users)
}

// A database whose migration stopped after amplop's own files, e.g. when
// the workflow tables' step failed, is refused until its next [Migrate],
// which makes them.
func TestMigrateUpgrade(t *testing.T) {
	// Given a database with amplop's tables but no workflow tables.
	url := postgrestest.Empty(t)
	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	defer db.Close()
	provider, err := thisProgram.newProvider(db)
	require.NoError(t, err)
	_, err = provider.Up(t.Context())
	require.NoError(t, err)
	err = openWorkflowTables(t.Context(), url)
	require.ErrorContains(t, err, "run amplop migrate")

	// When it migrates.
	err = Migrate(t.Context(), databaseSettings(url), nil, discard)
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
			errs[i] = Migrate(t.Context(), databaseSettings(url), nil, discard)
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

// An index of the workflow tables that a stop cut off while DBOS built it,
// which PostgreSQL then keeps as invalid, is built again by the next
// [Migrate]. DBOS does not document that it does, and amplop start rests on
// it when it is asked to stop during an update.
func TestMigrateUnfinishedIndex(t *testing.T) {
	// Given an invalid index under the name of one that DBOS 1.11.0 builds
	// outside a transaction in step 142, and a version that says the step has
	// not run. A unique index over a name two runs share fails as it is
	// built, which leaves it as a cut-off build does.
	const index = "idx_workflow_status_object_id"
	const before = 141
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	newest := workflowTablesVersion(t, conn)
	for _, statement := range []string{
		"DROP INDEX dbos." + index,
		"INSERT INTO dbos.workflow_status (workflow_uuid, name) VALUES ('first', 'shared'), ('second', 'shared')",
	} {
		_, err = conn.Exec(t.Context(), statement)
		require.NoError(t, err)
	}
	_, err = conn.Exec(t.Context(), "CREATE UNIQUE INDEX CONCURRENTLY "+index+" ON dbos.workflow_status (name)")
	require.ErrorContains(t, err, "could not create unique index")
	_, err = conn.Exec(t.Context(), "UPDATE dbos.dbos_migrations SET version = $1", before)
	require.NoError(t, err)
	valid := func() bool {
		var valid bool
		require.NoError(t, conn.QueryRow(t.Context(), "SELECT indisvalid FROM pg_index WHERE indexrelid = $1::regclass", "dbos."+index).Scan(&valid))
		return valid
	}
	require.False(t, valid())

	// When it migrates.
	err = Migrate(t.Context(), databaseSettings(url), nil, discard)

	// Then
	require.NoError(t, err)
	assert.True(t, valid(), "the index is still invalid")
	assert.Equal(t, newest, workflowTablesVersion(t, conn))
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
	err = Migrate(t.Context(), databaseSettings(url), nil, discard)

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
	err = conn.QueryRow(t.Context(), "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema', 'dbos') AND tablename <> 'goose_db_version'").Scan(&tables)
	require.NoError(t, err)
	assert.Equal(t, 0, tables)

	_, err = provider.Up(t.Context())
	require.NoError(t, err)
}

// resetProvider returns a Goose provider for the database at url that runs
// what make db-reset runs, with no version recorded.
func resetProvider(t *testing.T, url string) *goose.Provider {
	t.Helper()
	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })
	provider, err := goose.NewProvider(goose.DialectPostgres, db, os.DirFS("reset"), goose.WithDisableVersioning(true))
	require.NoError(t, err)
	return provider
}

// countTables returns how many tables conn's database holds in every schema
// but PostgreSQL's own, so one that a reset forgets counts.
func countTables(t *testing.T, conn *pgx.Conn) int {
	t.Helper()
	var tables int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')").Scan(&tables))
	return tables
}

// make db-reset empties a database whatever migrations made it, also one
// whose files are gone, and the migrations then apply from nothing.
func TestReset(t *testing.T) {
	// Given a migrated database with a table no migration makes, which holds
	// on to one that a migration does.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), "CREATE TABLE left_over (user_id bigint REFERENCES users (id))")
	require.NoError(t, err)

	// When it is reset.
	_, err = resetProvider(t, url).Up(t.Context())

	// Then no table is left, and amplop migrate makes them all again.
	require.NoError(t, err)
	assert.Zero(t, countTables(t, conn))
	require.NoError(t, Migrate(t.Context(), databaseSettings(url), nil, discard))
	requireWorkflowTables(t, url)
	_, err = conn.Exec(t.Context(), "SELECT FROM users")
	require.NoError(t, err)
}

// make db-reset refuses while amplop runs on the database: a worker saves
// its schedules and queues only when it starts, so one that went on would do
// no background work, and nothing would say so.
func TestResetWhileRunning(t *testing.T) {
	// Given a database a copy of amplop is connected to, under the name its
	// pool gives (poolName in internal/server).
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	before := countTables(t, conn)
	running, err := Open(t.Context(), databaseSettings(url), "amplop all worker")
	require.NoError(t, err)
	defer running.Close()

	// When it is reset.
	_, err = resetProvider(t, url).Up(t.Context())

	// Then it is refused with what to do, and nothing is dropped.
	require.ErrorContains(t, err, "amplop is running on this database: stop it")
	assert.Equal(t, before, countTables(t, conn))

	// And once the copy stops, the reset goes through.
	running.Close()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var sessions int
		require.NoError(c, conn.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'amplop all worker'").Scan(&sessions))
		assert.Zero(c, sessions)
	}, time.Minute, 5*time.Millisecond, "the copy's connections did not end")
	_, err = resetProvider(t, url).Up(t.Context())
	require.NoError(t, err)
	assert.Zero(t, countTables(t, conn))
}

// No time column of amplop's has a default: every insert passes the time
// of the clock amplop counts by, which a database default would replace
// with the database's own.
func TestMigrateNoTimeDefaults(t *testing.T) {
	conn := migratedConn(t)

	rows, err := conn.Query(t.Context(), `SELECT table_name || '.' || column_name FROM information_schema.columns
		WHERE table_schema NOT IN ('pg_catalog', 'information_schema', 'dbos') AND data_type = 'timestamp with time zone' AND column_default IS NOT NULL
		ORDER BY 1`)
	require.NoError(t, err)
	defaults, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)

	assert.Empty(t, defaults, "a time column has a default: drop it, and insert the time the feature is given")
}

// The schema transient holds what a backup leaves out; the comment above
// its CREATE SCHEMA says which tables those are. The database shows part
// of it, so a table in the wrong place fails here: a restore would lose
// one that lasts, and bring back one whose rows ended. So does a reference
// that emptying the schema after a restore would fail on.
func TestTransientTables(t *testing.T) {
	const tables = `SELECT c.oid::regclass::text FROM pg_class c JOIN pg_namespace n ON n.oid = c.relnamespace
		LEFT JOIN pg_attribute ends ON ends.attrelid = c.oid AND ends.attname = 'expires_at'
		WHERE c.relkind IN ('r', 'p') AND `
	// Given
	conn := migratedConn(t)
	for _, c := range []struct{ name, query, problem string }{
		{
			"every row in transient ends", tables + `n.nspname = 'transient'
				AND (ends.attname IS NULL OR NOT ends.attnotnull OR ends.atttypid <> 'timestamptz'::regtype)`,
			"in transient without expires_at timestamptz NOT NULL: a backup would leave out rows that last",
		},
		{
			"no row outside transient ends", tables + `n.nspname NOT IN ('transient', 'dbos', 'pg_catalog', 'information_schema')
				AND ends.attname IS NOT NULL`,
			"outside transient with expires_at: a restore would bring back rows that ended. Move it there if amplop is whole without its rows, as the comment above CREATE SCHEMA transient asks; if not, give this test a list of such tables, each with its reason",
		},
		{
			"nothing outside transient refers to it", `SELECT f.conrelid::regclass::text || ' to ' || f.confrelid::regclass::text FROM pg_constraint f
				JOIN pg_class here ON here.oid = f.conrelid JOIN pg_class there ON there.oid = f.confrelid
				WHERE f.contype = 'f' AND there.relnamespace = 'transient'::regnamespace AND here.relnamespace <> there.relnamespace`,
			"refers to a table in transient: a restore without its rows would fail",
		},
		{
			"a reference inside transient cascades", `SELECT f.conrelid::regclass::text || ' to ' || f.confrelid::regclass::text FROM pg_constraint f
				JOIN pg_class here ON here.oid = f.conrelid JOIN pg_class there ON there.oid = f.confrelid
				WHERE f.contype = 'f' AND there.relnamespace = 'transient'::regnamespace AND here.relnamespace = there.relnamespace
				AND f.confdeltype <> 'c'`,
			"refers to another table in transient without ON DELETE CASCADE: preparing a restored database empties them in any order, and would fail",
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When
			rows, err := conn.Query(t.Context(), c.query)
			require.NoError(t, err)
			found, err := pgx.CollectRows(rows, pgx.RowTo[string])

			// Then
			require.NoError(t, err)
			assert.Empty(t, found, c.problem)
		})
	}
}

// madeDatabase returns the URL of a new empty database made with the
// CREATE DATABASE clauses given, e.g. a locale, and drops it when the test
// ends. name must be one no other test uses.
func madeDatabase(t *testing.T, name, clauses string) string {
	t.Helper()

	address, err := url.Parse(postgrestest.Empty(t))
	require.NoError(t, err)
	admin, err := pgx.Connect(t.Context(), address.String())
	require.NoError(t, err)
	_, err = admin.Exec(t.Context(), "CREATE DATABASE "+name+" "+clauses)
	require.NoError(t, err)
	t.Cleanup(func() {
		defer admin.Close(context.Background())
		_, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		require.NoError(t, err)
	})

	address.Path = "/" + name
	return address.String()
}

// The locales whose sort order an update can change, as CREATE DATABASE
// clauses.
const (
	libcLocale = "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER libc LOCALE 'en_US.utf8'"
	icuLocale  = "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER icu ICU_LOCALE 'und'"
	// Named like amplop's own, but the operating system's.
	libcSameName = "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER libc LOCALE 'C.UTF-8'"
)

// A database with another encoding, or a locale whose sort order an update
// can change, is refused before anything is made in it. The error says what
// the database has and how to make the right one, and names the setting
// only where it helps.
func TestMigrateOtherLocale(t *testing.T) {
	const setting = "AMPLOP_DATABASE_ALLOW_UNSAFE_LOCALE=true"
	for _, c := range []struct {
		name, clauses string
		allowUnsafe   bool
		has           string
		namesSetting  bool
	}{
		{"libc", libcLocale, false, "the libc locale en_US.utf8", true},
		{"icu", icuLocale, false, "the icu locale und", true},
		{"libc_same_name", libcSameName, false, "the libc locale C.UTF-8", true},
		{"ascii", "TEMPLATE template0 ENCODING 'SQL_ASCII' LOCALE_PROVIDER builtin LOCALE 'C'", false, "the encoding SQL_ASCII", false},
		{"ascii_with_the_setting", "TEMPLATE template0 ENCODING 'SQL_ASCII' LOCALE_PROVIDER builtin LOCALE 'C'", true, "the encoding SQL_ASCII", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a database made otherwise.
			dbURL := madeDatabase(t, "other_locale_"+c.name, c.clauses)
			settings := databaseSettings(dbURL)
			settings.AllowUnsafeLocale = c.allowUnsafe

			// When it is migrated.
			err := Migrate(t.Context(), settings, nil, discard)

			// Then it is refused, and holds no table.
			require.ErrorContains(t, err, c.has)
			require.ErrorContains(t, err, "CREATE DATABASE <name> "+databaseClauses)
			assert.Equal(t, c.namesSetting, strings.Contains(err.Error(), setting))
			conn, err := pgx.Connect(t.Context(), dbURL)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			assert.Zero(t, countTables(t, conn))
		})
	}
}

// The command the refusal gives makes a database that is accepted.
func TestMigrateNamedCommand(t *testing.T) {
	// Given a database made by it.
	dbURL := madeDatabase(t, "named_command", databaseClauses)

	// When it is migrated.
	err := Migrate(t.Context(), databaseSettings(dbURL), nil, discard)

	// Then nothing is refused.
	require.NoError(t, err)
}

// With the setting, a locale whose sort order an update can change is
// accepted, with a warning on every run.
func TestMigrateOtherLocaleAllowed(t *testing.T) {
	for name, clauses := range map[string]string{
		"libc":           libcLocale,
		"icu":            icuLocale,
		"libc_same_name": libcSameName,
	} {
		t.Run(name, func(t *testing.T) {
			// Given a database with such a locale, migrated once.
			settings := databaseSettings(madeDatabase(t, "allowed_locale_"+name, clauses))
			settings.AllowUnsafeLocale = true
			require.NoError(t, Migrate(t.Context(), settings, nil, discard))

			// When it is migrated again.
			var logs bytes.Buffer
			err := Migrate(t.Context(), settings, nil, slog.New(slog.NewTextHandler(&logs, nil)))

			// Then it is accepted, with the warning.
			require.NoError(t, err)
			assert.Contains(t, logs.String(), `level=WARN msg="the database's locale is not PostgreSQL's builtin C.UTF-8`)
		})
	}
}

// changedLocale returns the settings, which accept its locale, of a new
// migrated database made with clauses, whose locale had another version
// when it was made: version, or none when it is nil. It also returns a
// connection to it, closed when the test ends.
func changedLocale(t *testing.T, name, clauses string, version *string) (Settings, *pgx.Conn) {
	t.Helper()

	dbURL := madeDatabase(t, name, clauses)
	settings := databaseSettings(dbURL)
	settings.AllowUnsafeLocale = true
	require.NoError(t, Migrate(t.Context(), settings, nil, discard))
	conn, err := pgx.Connect(t.Context(), dbURL)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	_, err = conn.Exec(t.Context(), "UPDATE pg_database SET datcollversion = $1 WHERE datname = $2", version, name)
	require.NoError(t, err)
	return settings, conn
}

// Once PostgreSQL finds another version of an accepted locale, e.g. after
// an update of the operating system, the database is refused, with where
// the repair stands.
func TestMigrateOtherLocaleChanged(t *testing.T) {
	for _, c := range []struct {
		name, clauses string
		version       *string
	}{
		{"libc", libcLocale, new("older")},
		// A database made where the C library has no version, e.g. in the
		// Alpine image.
		{"libc_none", libcLocale, nil},
		{"icu", icuLocale, new("older")},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given
			settings, _ := changedLocale(t, "changed_locale_"+c.name, c.clauses, c.version)

			// When
			err := Migrate(t.Context(), settings, nil, discard)

			// Then
			require.ErrorContains(t, err, "the sort order of the database")
			require.ErrorContains(t, err, "Migrations in backend/README.md")
		})
	}
}

// The two commands backend/README.md, "Migrations", gives make a database
// whose locale changed accepted again.
func TestMigrateOtherLocaleRepaired(t *testing.T) {
	for name, clauses := range map[string]string{"libc": libcLocale, "icu": icuLocale} {
		t.Run(name, func(t *testing.T) {
			// Given a database whose locale changed, then was repaired.
			database := "repaired_locale_" + name
			settings, conn := changedLocale(t, database, clauses, new("older"))
			_, err := conn.Exec(t.Context(), "REINDEX DATABASE "+database)
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), "ALTER DATABASE "+database+" REFRESH COLLATION VERSION")
			require.NoError(t, err)

			// When it is migrated.
			err = Migrate(t.Context(), settings, nil, discard)

			// Then it is accepted.
			require.NoError(t, err)
		})
	}
}

// Every locale that always sorts by code point is accepted without the
// setting, and without a warning.
func TestMigrateCodePointLocale(t *testing.T) {
	for name, clauses := range map[string]string{
		"libc_c":               "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER libc LOCALE 'C'",
		"builtin_c":            "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER builtin BUILTIN_LOCALE 'C'",
		"builtin_unicode_fast": "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER builtin BUILTIN_LOCALE 'PG_UNICODE_FAST'",
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			settings := databaseSettings(madeDatabase(t, "code_point_"+name, clauses))
			var logs bytes.Buffer

			// When
			err := Migrate(t.Context(), settings, nil, slog.New(slog.NewTextHandler(&logs, nil)))

			// Then
			require.NoError(t, err)
			assert.NotContains(t, logs.String(), "level=WARN")
		})
	}
}

// gooseProvider returns a Goose provider for the database at url, e.g. to
// undo its migrations.
func gooseProvider(t *testing.T, url string) *goose.Provider {
	t.Helper()

	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	t.Cleanup(func() { db.Close() })

	provider, err := thisProgram.newProvider(db)
	require.NoError(t, err)
	return provider
}

// A server of another PostgreSQL major is refused, before the session is set
// up and before a table is made, and the error says which file names the
// right one.
func TestMigrateOtherPostgres(t *testing.T) {
	for name, needed := range map[string]int{
		"an older server is refused": postgresMajor + 1,
		"a newer server is refused":  postgresMajor - 1,
	} {
		t.Run(name, func(t *testing.T) {
			// Given a release that needs another major than the server's, and a
			// database that refuses every setting of a session, as an older
			// PostgreSQL refuses one it lacks.
			dbURL := postgrestest.Empty(t)
			conn, err := pgx.Connect(t.Context(), dbURL)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			_, err = conn.Exec(t.Context(), trapped(`
				CREATE FUNCTION trap.set_config(name text, value text, local boolean) RETURNS text LANGUAGE plpgsql AS $$
					BEGIN RAISE EXCEPTION 'refused: %', name; END $$`))
			require.NoError(t, err)
			other := thisProgram
			other.postgresMajor = needed

			// When it updates the database.
			err = other.migrate(t.Context(), databaseSettings(dbURL), nil, discard)

			// Then it is refused, and holds no table.
			require.ErrorContains(t, err, fmt.Sprintf("runs on PostgreSQL %d, and this release of amplop needs PostgreSQL %d: take the release's compose.yaml", postgresMajor, needed))
			assert.Zero(t, countTables(t, conn))
		})
	}
}
