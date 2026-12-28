package postgres

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"io/fs"
	"log/slog"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// newestOf returns the number of p's newest migration. It needs no database.
func newestOf(t *testing.T, p program) int64 {
	t.Helper()
	// Opens no connection until a query needs one.
	db, err := sql.Open("pgx", "")
	require.NoError(t, err)
	defer db.Close()
	provider, err := p.newProvider(db)
	require.NoError(t, err)
	return newestMigration(provider)
}

// laterProgram returns a made-up release after this one, which knows
// previous as the release before it: this program's migrations, and one more
// for each of statements, numbered on from its newest.
func laterProgram(t *testing.T, previous release, statements ...string) program {
	t.Helper()
	files := fstest.MapFS{}
	names, err := fs.Glob(migrations, "migrations/*.sql")
	require.NoError(t, err)
	for _, name := range names {
		content, err := fs.ReadFile(migrations, name)
		require.NoError(t, err)
		files[name] = &fstest.MapFile{Data: content}
	}
	number := newestOf(t, thisProgram)
	for _, statement := range statements {
		number++
		files[fmt.Sprintf("migrations/%05d_later.sql", number)] = &fstest.MapFile{Data: []byte("-- +goose Up\n" + statement + ";\n")}
	}
	return program{files: files, previous: previous}
}

// The migrations of the made-up later releases.
const (
	addFirst  = "CREATE TABLE added_first (id bigint)"
	addSecond = "CREATE TABLE added_second (id bigint)"
	fail      = "SELECT 1 / 0"
)

// openAs opens the database at url as p does for a command, and closes it.
// It returns p's refusal.
func openAs(t *testing.T, p program, url string) error {
	t.Helper()
	pool, err := p.open(t.Context(), databaseSettings(url), "amplop test")
	if err != nil {
		return err
	}
	pool.Close()
	return nil
}

// checks are the two ways a program meets the database at a URL, by what they
// do. Each returns the program's refusal.
var checks = map[string]func(*testing.T, program, string) error{
	"opened": openAs,
	"migrated": func(t *testing.T, p program, url string) error {
		return p.migrate(t.Context(), databaseSettings(url), discard)
	},
}

// savedState returns what a program reads in the database at url.
func savedState(t *testing.T, url string) databaseState {
	t.Helper()
	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	defer db.Close()
	state, err := readState(t.Context(), db)
	require.NoError(t, err)
	return state
}

// Which databases a program may update and use, and what each refusal tells
// the operator to do.
func TestCheckState(t *testing.T) {
	const (
		notUpdated = `the database "amplop" is not updated for this release yet: run amplop migrate, then this command again`
		tooNew     = `the database "amplop" needs amplop v0.3.0 or a later release: start one of those. To run this release, restore a backup from before the upgrade`
		unfinished = `no release has finished updating the database "amplop", which has migration 12, and this release's newest is 9: start the release that began the update, or give this one an empty database`
	)
	// The releases a major release needs on the way to it.
	major := []release{{"v0.5.0", 20}, {"v1.0.0", 30}}
	for name, c := range map[string]struct {
		newest       int64
		installFirst []release
		applied      int64
		oldest       *release
		// The refusals' whole texts, empty for none.
		update, use string
	}{
		"an empty database is only updated": {
			newest: 9, use: notUpdated,
		},
		"an empty database skipped no release": {
			newest: 31, installFirst: major, use: notUpdated,
		},
		"a first install that stopped among the files is finished": {
			newest: 9, applied: 4, use: notUpdated,
		},
		"a first install that stopped skipped no release": {
			newest: 31, installFirst: major, applied: 4, use: notUpdated,
		},
		"a first install that stopped after the files is finished": {
			newest: 9, applied: 9, use: notUpdated,
		},
		"a first install a later release began is refused": {
			newest: 9, applied: 12, update: unfinished, use: unfinished,
		},
		"a database this release updated is used": {
			newest: 9, applied: 9, oldest: &release{"v0.1.0", 8},
		},
		"a database an older release updated is only updated": {
			newest: 9, applied: 8, oldest: &release{"v0.1.0", 7}, use: notUpdated,
		},
		"a database the next release updated is used": {
			newest: 9, applied: 12, oldest: &release{"v0.2.0", 9},
		},
		"a database the next release stopped updating is used": {
			newest: 9, applied: 10, oldest: &release{"v0.1.0", 8},
		},
		"a database two releases on is refused by name": {
			newest: 9, applied: 13, oldest: &release{"v0.3.0", 12}, update: tooNew, use: tooNew,
		},
		"a migration rolled back in development is applied again": {
			newest: 9, applied: 8, oldest: &release{}, use: notUpdated,
		},
		// The first release knows none before it, so it keeps none out, also
		// one whose migrations are numbered lower.
		"a database of the first release refuses no program": {
			newest: 1, applied: 9, oldest: &release{},
		},
		"two skipped releases are named in order": {
			newest: 31, installFirst: major, applied: 10, oldest: &release{"v0.1.0", 9},
			update: `the database "amplop" cannot be updated to this release directly: install amplop v0.5.0, then v1.0.0, then this release`,
			use:    `the database "amplop" cannot be updated to this release directly: install amplop v0.5.0, then v1.0.0, then this release`,
		},
		"only a release still missing is named": {
			newest: 31, installFirst: major, applied: 20, oldest: &release{"v0.4.0", 18},
			update: `the database "amplop" cannot be updated to this release directly: install amplop v1.0.0, then this release`,
			use:    `the database "amplop" cannot be updated to this release directly: install amplop v1.0.0, then this release`,
		},
		"a database with every release on the way is updated": {
			newest: 31, installFirst: major, applied: 30, oldest: &release{"v0.5.0", 20}, use: notUpdated,
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			state := databaseState{name: "amplop", applied: c.applied, oldest: c.oldest}

			// When
			update := checkUpdate(c.newest, c.installFirst, state)
			use := checkUse(c.newest, c.installFirst, state)

			// Then
			requireRefusal(t, c.update, update)
			requireRefusal(t, c.use, use)
		})
	}
}

// requireRefusal checks that err says want, or is nil when want is empty.
func requireRefusal(t *testing.T, want string, err error) {
	t.Helper()
	if want == "" {
		require.NoError(t, err)
		return
	}
	require.EqualError(t, err, want)
}

// Opening an empty database refuses it and makes nothing in it, not even the
// table Goose records migrations in.
func TestOpenEmpty(t *testing.T) {
	// Given
	url := postgrestest.Empty(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())

	// When
	_, err = Open(t.Context(), databaseSettings(url), "amplop test")

	// Then
	require.ErrorContains(t, err, "run amplop migrate")
	assert.Zero(t, countTables(t, conn))
}

// Opening a database where no schema of the search path exists refuses it as
// it does an empty one.
func TestOpenNoSchema(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t) + "&options=-c%20search_path%3Dmissing"

	// When
	err := openAs(t, thisProgram, url)

	// Then
	require.ErrorContains(t, err, "run amplop migrate")
}

// A refused open leaves no session on the database.
func TestOpenRefusedSessions(t *testing.T) {
	for name, open := range openers {
		t.Run(name+" leaves no session", func(t *testing.T) {
			t.Parallel()

			// Given a database that opening refuses.
			url := postgrestest.Empty(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			defer conn.Close(context.Background())

			// When
			_, err = open(t.Context(), databaseSettings(url), "amplop refused")

			// Then PostgreSQL ends the session a moment after the client
			// closed it.
			require.ErrorContains(t, err, "run amplop migrate")
			require.EventuallyWithT(t, func(c *assert.CollectT) {
				var sessions int
				require.NoError(c, conn.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = 'amplop refused'").Scan(&sessions))
				assert.Zero(c, sessions)
			}, time.Minute, 5*time.Millisecond, "the refused open left a session")
		})
	}
}

// A database whose state cannot be read is refused with what was read: the
// error is printed with nothing before it.
func TestUnreadableState(t *testing.T) {
	for name, c := range map[string]struct{ change, want string }{
		// PostgreSQL searches its own schema first only when the search path
		// does not name it (https://www.postgresql.org/docs/18/ddl-schemas.html,
		// "The System Catalog Schema").
		"a failed look for the tables is named": {`CREATE SCHEMA trap;
			CREATE FUNCTION trap.current_schema() RETURNS name LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused by the test'; END $$;
			DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET search_path = trap, public, pg_catalog', current_database()); END $$`, "refused by the test"},
		"a failed read of amplop's row is named": {"ALTER TABLE oldest_program DROP COLUMN release", `column "release" does not exist`},
		"a missing version of Goose's is named":  {"TRUNCATE goose_db_version", "latest version"},
	} {
		for action, check := range checks {
			t.Run(name+", "+action, func(t *testing.T) {
				// Given
				url := postgrestest.Migrated(t)
				conn, err := pgx.Connect(t.Context(), url)
				require.NoError(t, err)
				defer conn.Close(context.Background())
				_, err = conn.Exec(t.Context(), c.change)
				require.NoError(t, err)

				// When
				err = check(t, thisProgram, url)

				// Then
				require.ErrorContains(t, err, "read which migrations the database has: ")
				require.ErrorContains(t, err, c.want)
			})
		}
	}
}

// Another application's tables, in a schema further down the search path, are
// not taken for amplop's.
func TestMigrateSharedDatabase(t *testing.T) {
	// Given an empty schema of amplop's own, first in the path, with a name
	// SQL must quote, and in public tables of the names the check looks for,
	// with higher numbers than this release has.
	url := postgrestest.Empty(t) + "&options=-c%20search_path%3D%22App%22,public"
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), `CREATE SCHEMA "App";
		CREATE TABLE public.goose_db_version AS SELECT 1000000::bigint AS version_id;
		CREATE TABLE public.oldest_program AS SELECT 1000000::bigint AS newest_migration, 'v9.8.7' AS release`)
	require.NoError(t, err)

	// When
	err = Migrate(t.Context(), databaseSettings(url), discard)

	// Then
	require.NoError(t, err)
	assert.Equal(t, newestOf(t, thisProgram), savedState(t, url).applied)
	require.NoError(t, openAs(t, thisProgram, url))
}

// lineHandler is a log handler that runs then on each line with message, and
// writes nothing.
type lineHandler struct {
	slog.Handler
	message string
	then    func()
}

func (lineHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h lineHandler) Handle(_ context.Context, record slog.Record) error {
	if record.Message == h.message {
		h.then()
	}
	return nil
}

// An update that loses the database says at which step.
func TestMigrateLostDatabase(t *testing.T) {
	// The line amplop's own files end with on a database that has them all.
	const filesDone = "database up to date"
	for name, c := range map[string]struct {
		// lose makes the step fail. db is the update's own handle, on the
		// database called database.
		lose func(t *testing.T, db *sql.DB, database string)
		// after is the line the update logs just before, empty for its start.
		after, want string
	}{
		"lost before the first read, it names the read": {
			lose: func(t *testing.T, db *sql.DB, _ string) { require.NoError(t, db.Close()) },
			want: "read which migrations the database has: ",
		},
		"lost before the workflow tables, it names them": {
			// Their pool is a new one. PostgreSQL refuses this to a session on
			// the same database.
			lose: func(t *testing.T, _ *sql.DB, database string) {
				other, err := pgx.Connect(t.Context(), postgrestest.Empty(t))
				require.NoError(t, err)
				defer other.Close(context.Background())
				_, err = other.Exec(t.Context(), "ALTER DATABASE "+database+" WITH ALLOW_CONNECTIONS false")
				require.NoError(t, err)
			},
			after: filesDone, want: "migrate workflow tables: ",
		},
		"lost before the last step, it names the row": {
			lose:  func(t *testing.T, db *sql.DB, _ string) { require.NoError(t, db.Close()) },
			after: filesDone, want: "save the oldest release that may run on the database: ",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			url := postgrestest.Migrated(t)
			database := savedState(t, url).name
			db, err := sql.Open("pgx", url)
			require.NoError(t, err)
			defer db.Close()
			logger := discard
			if c.after == "" {
				c.lose(t, db, database)
			} else {
				logger = slog.New(lineHandler{slog.DiscardHandler, c.after, func() { c.lose(t, db, database) }})
			}

			// When
			err = thisProgram.update(t.Context(), db, databaseSettings(url), logger)

			// Then
			require.ErrorContains(t, err, c.want)
		})
	}
}

// A program that holds two migrations with one number, as a merge of two
// branches can make, opens and updates nothing.
func TestProgramDuplicateMigration(t *testing.T) {
	for action, check := range checks {
		t.Run("a database is not "+action, func(t *testing.T) {
			// Given
			url := postgrestest.Migrated(t)
			migration := &fstest.MapFile{Data: []byte("-- +goose Up\n" + addFirst + ";\n")}
			twice := program{files: fstest.MapFS{"migrations/00001_one.sql": migration, "migrations/00001_two.sql": migration}}

			// When
			err := check(t, twice, url)

			// Then
			require.ErrorContains(t, err, "duplicate")
		})
	}
}

// A finished update lets the release before it run on the database, and no
// older one: that one is refused by the name of the oldest that may.
func TestMigrateOldestProgram(t *testing.T) {
	// Given a database this release and then the next one updated, and the
	// release after that.
	url := postgrestest.Migrated(t)
	newest := newestOf(t, thisProgram)
	next := laterProgram(t, release{"v0.1.0", newest}, addFirst)
	afterNext := laterProgram(t, release{"v0.2.0", newest + 1}, addFirst, addSecond)
	require.NoError(t, next.migrate(t.Context(), databaseSettings(url), discard))

	// When
	err := afterNext.migrate(t.Context(), databaseSettings(url), discard)

	// Then
	require.NoError(t, err)
	assert.Equal(t, &release{"v0.2.0", newest + 1}, savedState(t, url).oldest)
	require.NoError(t, openAs(t, next, url))
	require.ErrorContains(t, openAs(t, thisProgram, url), "needs amplop v0.2.0 or a later release")
}

// Of two releases with one newest migration, the row keeps the older: the
// check compares numbers, so it cannot tell the two apart.
func TestMigrateSameMigration(t *testing.T) {
	// Given a database updated by a next release with no migration of its own,
	// and the release after that. No release has their names, so none is in
	// release.go.
	url := postgrestest.Migrated(t)
	newest := newestOf(t, thisProgram)
	next := laterProgram(t, release{"next", newest})
	afterNext := laterProgram(t, release{"after next", newest}, addFirst)
	require.NoError(t, next.migrate(t.Context(), databaseSettings(url), discard))
	before := savedState(t, url).oldest

	// When
	err := afterNext.migrate(t.Context(), databaseSettings(url), discard)

	// Then
	require.NoError(t, err)
	assert.Equal(t, before, savedState(t, url).oldest)
	require.NoError(t, openAs(t, thisProgram, url))
}

// An older release that may run on the database finds nothing to apply, says
// that the database is newer than itself, and lets no older one back in.
func TestMigrateNewerDatabase(t *testing.T) {
	// Given a database the release after next updated.
	url := postgrestest.Migrated(t)
	newest := newestOf(t, thisProgram)
	next := laterProgram(t, release{"v0.1.0", newest}, addFirst)
	afterNext := laterProgram(t, release{"v0.2.0", newest + 1}, addFirst, addSecond)
	require.NoError(t, afterNext.migrate(t.Context(), databaseSettings(url), discard))
	before := savedState(t, url)
	var logs bytes.Buffer

	// When the next release migrates it.
	err := next.migrate(t.Context(), databaseSettings(url), slog.New(slog.NewTextHandler(&logs, nil)))

	// Then
	require.NoError(t, err)
	assert.Contains(t, logs.String(), `level=INFO msg="the database has migrations of a later release, and this release may run on it: nothing to apply"`)
	assert.NotContains(t, logs.String(), `msg="database up to date"`)
	assert.Equal(t, before, savedState(t, url))
}

// An update that fails halfway keeps no release out: the one before still
// runs on the database and migrates it.
func TestMigrateFailedUpdate(t *testing.T) {
	// Given a database this release updated, and a next release whose second
	// migration fails.
	url := postgrestest.Migrated(t)
	newest := newestOf(t, thisProgram)
	before := savedState(t, url)
	broken := laterProgram(t, release{"v0.1.0", newest}, addFirst, fail)

	// When the next release updates it.
	err := broken.migrate(t.Context(), databaseSettings(url), discard)

	// Then its first migration stays, and the oldest release is the one
	// before the update.
	require.ErrorContains(t, err, "division by zero")
	after := savedState(t, url)
	assert.Equal(t, newest+1, after.applied)
	assert.Equal(t, before.oldest, after.oldest)
	require.NoError(t, openAs(t, thisProgram, url))
	require.NoError(t, thisProgram.migrate(t.Context(), databaseSettings(url), discard))
}

// A first install that stops at the workflow tables has not finished: no
// release is saved as the oldest, so no command runs on the database.
func TestMigrateFailedWorkflowTables(t *testing.T) {
	// Given an empty database where the workflow tables cannot be made.
	url := postgrestest.Empty(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), "CREATE SCHEMA dbos CREATE VIEW dbos_migrations AS SELECT 'none' AS version")
	require.NoError(t, err)

	// When
	err = Migrate(t.Context(), databaseSettings(url), discard)

	// Then amplop's own files stay, and the database is not taken for a
	// finished one.
	require.ErrorContains(t, err, "migrate workflow tables: ")
	state := savedState(t, url)
	assert.Equal(t, newestOf(t, thisProgram), state.applied)
	assert.Nil(t, state.oldest)
	require.ErrorContains(t, openAs(t, thisProgram, url), "run amplop migrate")
}

// An update whose last step fails says which.
func TestMigrateOldestProgramFails(t *testing.T) {
	// Given a database that takes no such row.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), "ALTER TABLE oldest_program ADD CONSTRAINT refuse_all CHECK (newest_migration < 0) NOT VALID")
	require.NoError(t, err)

	// When
	err = Migrate(t.Context(), databaseSettings(url), discard)

	// Then
	require.ErrorContains(t, err, "save the oldest release that may run on the database: ")
}

// A release that needs others installed first refuses an older release's
// database by their names, whether it updates it, before it applies anything,
// or opens it. It updates an empty one.
func TestMigrateSkippedRelease(t *testing.T) {
	// Given a release that needs the one before it.
	newest := newestOf(t, thisProgram)
	previous := release{"v0.2.0", newest + 1}
	major := laterProgram(t, previous, addFirst, addSecond)
	major.installFirst = []release{previous}

	t.Run("a database two releases back is not updated", func(t *testing.T) {
		url := postgrestest.Migrated(t)
		before := savedState(t, url)

		// When
		err := major.migrate(t.Context(), databaseSettings(url), discard)

		// Then
		require.ErrorContains(t, err, "install amplop v0.2.0, then this release")
		assert.Equal(t, before, savedState(t, url))
	})

	t.Run("a database two releases back is not opened", func(t *testing.T) {
		url := postgrestest.Migrated(t)

		// When
		err := openAs(t, major, url)

		// Then
		require.ErrorContains(t, err, "install amplop v0.2.0, then this release")
	})

	t.Run("an empty database is updated", func(t *testing.T) {
		url := postgrestest.Empty(t)

		// When
		err := major.migrate(t.Context(), databaseSettings(url), discard)

		// Then
		require.NoError(t, err)
		assert.Equal(t, &previous, savedState(t, url).oldest)
	})
}

// A program that waited for the migration lock judges the database as the
// update it waited for left it, not as it was before the wait.
func TestMigrateAfterWait(t *testing.T) {
	// Given a release that needs the next one first, and a database this one
	// updated, which it would refuse. It waits for the lock, which the test
	// holds.
	url := postgrestest.Migrated(t)
	newest := newestOf(t, thisProgram)
	next := laterProgram(t, release{"v0.1.0", newest}, addFirst)
	previous := release{"v0.2.0", newest + 1}
	major := laterProgram(t, previous, addFirst, addSecond)
	major.installFirst = []release{previous}
	db, err := sql.Open("pgx", url)
	require.NoError(t, err)
	defer db.Close()
	unlock, err := lockMigrations(t.Context(), db)
	require.NoError(t, err)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	migrated := make(chan error, 1)
	go func() { migrated <- major.migrate(t.Context(), databaseSettings(url), discard) }()
	// Goose asks for the lock again and again, so a session that waits is idle
	// after a query that got none.
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var waiting int
		require.NoError(c, conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_stat_activity WHERE datname = current_database()
			AND application_name = 'amplop migrate' AND state = 'idle' AND query LIKE '%pg_try_advisory_lock%'`).Scan(&waiting))
		assert.Equal(c, 1, waiting)
	}, time.Minute, 5*time.Millisecond, "the release did not wait for the lock")

	// When the next release updates the database and lets go of the lock.
	require.NoError(t, next.update(t.Context(), db, databaseSettings(url), discard))
	require.NoError(t, unlock())

	// Then the release that waited updates it too.
	require.NoError(t, postgrestest.Receive(t, migrated, "the release that waited did not end"))
	assert.Equal(t, &previous, savedState(t, url).oldest)
}

// An update holds the migration lock up to its last migration, so no other
// runs beside it.
func TestMigrateHoldsLock(t *testing.T) {
	// Given a look at the locks of the update's sessions at the line it logs
	// after its last migration.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	var held int
	look := lineHandler{slog.DiscardHandler, "workflow tables up to date", func() {
		require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM pg_locks l JOIN pg_stat_activity a USING (pid)
			WHERE l.locktype = 'advisory' AND l.granted AND a.datname = current_database() AND a.application_name = 'amplop migrate'`).Scan(&held))
	}}

	// When
	err = Migrate(t.Context(), databaseSettings(url), slog.New(look))

	// Then
	require.NoError(t, err)
	assert.Equal(t, 1, held)
}

// The table repeats the rules of a row for writes that skip [Migrate]:
// installed releases read it for good. Each row breaks one rule alone.
func TestOldestProgramChecks(t *testing.T) {
	for name, c := range map[string]struct{ statement, constraint string }{
		"a second row is refused":            {"INSERT INTO oldest_program (id, newest_migration, release) VALUES (false, 1, 'v0.1.0')", "oldest_program_id_check"},
		"a number below 0 is refused":        {"UPDATE oldest_program SET newest_migration = -1, release = 'v0.1.0'", "oldest_program_newest_migration_check"},
		"a number without a name is refused": {"UPDATE oldest_program SET newest_migration = 1, release = NULL", "oldest_program_named"},
		"an empty name is refused":           {"UPDATE oldest_program SET newest_migration = 1, release = ''", "oldest_program_release_check"},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			conn := migratedConn(t)

			// When
			_, err := conn.Exec(t.Context(), c.statement)

			// Then
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, checkViolation, pgErr.Code)
			assert.Equal(t, c.constraint, pgErr.ConstraintName)
		})
	}
}
