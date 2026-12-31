package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
)

// DBOSAppName is the AppName every DBOS context and client of amplop opens
// with. DBOS records it on each job, those the work after a restore saves too.
const DBOSAppName = "amplop"

const (
	// workflowTablesTimeout bounds opening DBOS's context, to migrate or to
	// check the workflow tables, as DBOS does by default when it migrates at
	// startup. DBOS retries a lost connection without limit, which would leave
	// a release hanging. The opening in prepareRestored ends only with its ctx.
	workflowTablesTimeout = 2 * time.Minute

	// migrateName is what the session of an update shows as in
	// pg_stat_activity.
	migrateName = "amplop migrate"

	// workflowTablesDone is the message logged once the workflow tables are at
	// the version this release needs, whether that took an update or not.
	workflowTablesDone = "workflow tables up to date"

	// dbosVersion is any fixed application version: without one DBOS reads the
	// whole binary to compute its own. No job is saved under it: dbosutil.InTx
	// gives each the version a worker resumes.
	dbosVersion = "1"

	// dbosShutdownTimeout bounds each stage of the shutdown of a DBOS
	// context that never launched, which has nothing running to wait for.
	dbosShutdownTimeout = time.Second
)

// Migrate applies every pending migration to the database settings names:
// amplop's own files, then the workflow tables DBOS keeps in the "dbos"
// schema. It logs what it applied to logger and returns the first error. It
// changes nothing in a database on a server of another PostgreSQL major than
// this release runs on, one whose encoding or locale amplop cannot rely on,
// one that a later release keeps this one out of, one whose first install a
// release with more migrations began and no release finished, and one that
// skipped a release it needed first, and returns an error that says what to
// do. If a restore is recorded in the database ([RecordRestore]), it then
// prepares the database for use with steps, one for each area, as
// prepareRestored says; it first refuses, changing nothing, when steps is
// empty or a copy of amplop still runs on the database. Once all is applied, it
// saves which release is now the oldest that may run on the database.
//
// DESIGN: DBOS takes no lock while migrating its tables, and two runs at once
// fail on each other's CREATE. One PostgreSQL lock covers both steps, so a
// second Migrate on the same database that has something to update waits, with
// no limit but ctx, then finds nothing to do. It returns an error when
// PostgreSQL stops answering while it waits. One with nothing to update does
// not wait: a copy that restarts during a backup, or while the next release's
// update runs, serves at once.
func Migrate(ctx context.Context, settings Settings, steps []RestoreSteps, logger *slog.Logger) error {
	return thisProgram.migrate(ctx, settings, steps, logger)
}

// migrate is [Migrate] as p runs it.
func (p program) migrate(ctx context.Context, settings Settings, steps []RestoreSteps, logger *slog.Logger) error {
	// 1. Open the update's one session, which refuses another PostgreSQL
	// major: the steps below are written for one. The same settings as Open
	// give it the same connect timeout and a name. Goose needs a database/sql
	// handle on it.
	cfg, err := poolConfig(settings, migrateName)
	if err != nil {
		return err
	}

	pool, err := openUpdateSession(ctx, cfg, p.postgresMajor)
	if err != nil {
		return err
	}
	defer pool.Close()
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close() //nolint:errcheck // Holds no connection of its own.

	// 2. Refuse a database whose encoding or locale amplop cannot rely on,
	// before anything is written to it.
	if err := checkLocale(ctx, db, settings.AllowUnsafeLocale, logger); err != nil {
		return err
	}

	// 3. Refuse before the wait a release the database's row keeps out: the
	// row is never lowered, so no update it waits for can let it in.
	provider, err := p.newProvider(db)
	if err != nil {
		return err
	}
	newest := newestMigration(provider)
	state, err := readState(ctx, db)
	if err != nil {
		return err
	}
	if err := checkOldest(newest, state); err != nil {
		return err
	}

	// 4. Take the migration lock, held until the update ends. While
	// another session holds it, only an update that has work waits.
	held, err := tryMigrationLock(ctx, db)
	if err != nil {
		return err
	}
	if !held {
		upToDate, lookErr := p.upToDate(ctx, pool, newest, state)
		if upToDate {
			logUnchanged(ctx, newest, state.applied, logger)
			logger.LogAttrs(ctx, slog.LevelInfo, workflowTablesDone)
			return nil
		}
		if err := waitForMigrationLock(ctx, db, logger); err != nil {
			return waitError(err, lookErr)
		}
	}
	defer releaseMigrationLock(db)

	// 5. Update the database, or refuse it, under the lock: another copy may
	// have updated it while this one waited.
	return p.update(ctx, pool, provider, steps, logger)
}

// update refuses a database p may not update and brings any other up to
// date, on pool, whose one session holds the migration lock. provider is
// Goose's of p's migrations on pool.
func (p program) update(ctx context.Context, pool *pgxpool.Pool, provider *goose.Provider, steps []RestoreSteps, logger *slog.Logger) error {
	db := stdlib.OpenDBFromPool(pool)
	defer db.Close() //nolint:errcheck // Holds no connection of its own.

	// 1. Refuse before anything is written.
	state, err := readState(ctx, db)
	if err != nil {
		return err
	}
	if err := checkUpdate(newestMigration(provider), p.installFirst, state); err != nil {
		return err
	}
	if state.restoreRecorded {
		if len(steps) == 0 {
			return fmt.Errorf("the database %q was restored, and only amplop itself can prepare it for use: run amplop migrate, then this command again", state.name)
		}
		// No copy can begin to serve after this look: [Open] refuses the
		// database until the record is gone.
		if err := CheckCopiesStopped(ctx, pool); err != nil {
			return err
		}
	}

	// 2. Apply amplop's files, then the workflow tables.
	if err := migrateFiles(ctx, provider, state.applied, logger); err != nil {
		return err
	}
	if err := migrateWorkflowTables(ctx, pool, logger); err != nil {
		return err
	}

	// 3. Prepare a restored database, after the files: its code is written for
	// this release's tables.
	if state.restoreRecorded {
		if err := prepareRestored(ctx, pool, steps, logger); err != nil {
			return err
		}
	}

	// 4. Raise the oldest program last: its row says that a release finished
	// updating the database.
	if err := p.raiseOldestProgram(ctx, db); err != nil {
		return fmt.Errorf("save the oldest release that may run on the database: %w", err)
	}
	return nil
}

// checkPostgresMajor refuses a server of another PostgreSQL major than needed.
func checkPostgresMajor(ctx context.Context, conn *pgx.Conn, needed int) error {
	var name string
	var major int
	// The major times 10,000, plus the minor
	// (https://www.postgresql.org/docs/18/libpq-status.html, PQserverVersion).
	const query = `SELECT current_database(), current_setting('server_version_num')::int / 10000`
	if err := conn.QueryRow(ctx, query).Scan(&name, &major); err != nil {
		return err
	}
	if major != needed {
		return fmt.Errorf("the database %q runs on PostgreSQL %d, and this release of amplop needs PostgreSQL %d: take the release's compose.yaml, which runs it, or, with a PostgreSQL of your own, use version %d. A database moves to another major version e.g. by a dump and a restore", name, major, needed, needed)
	}
	return nil
}

// databaseClauses are the clauses of CREATE DATABASE that make a database
// amplop accepts, on any PostgreSQL 18.
const databaseClauses = "TEMPLATE template0 ENCODING 'UTF8' LOCALE_PROVIDER builtin BUILTIN_LOCALE 'C.UTF-8'"

// checkLocale refuses a database whose encoding is not UTF8, or whose
// locale can come to sort differently: neither can change once the database
// is made. With allowUnsafe it accepts such a locale with a warning to
// logger, until PostgreSQL finds that its sort order may have changed.
//
// DESIGN: An index is built in the locale's order. A libc or ICU locale can
// sort differently after an update of the operating system or of ICU, and
// the index then misses rows without an error
// (https://www.postgresql.org/docs/18/sql-altercollation.html, Notes). Some
// hosts make the database themselves, so an operator there can accept that.
func checkLocale(ctx context.Context, db *sql.DB, allowUnsafe bool, logger *slog.Logger) error {
	var name, encoding, provider, locale string
	var changed bool
	// If the provider is libc, datlocale is NULL and datcollate is used
	// (https://www.postgresql.org/docs/18/catalog-pg-database.html). A
	// version is NULL where the C library has none, e.g. in the Alpine image,
	// so a move to or from one shows only with IS DISTINCT FROM. Where both
	// versions are NULL a change is never seen, and only the warning speaks.
	const query = `SELECT datname, pg_encoding_to_char(encoding), CASE datlocprovider
		WHEN 'b' THEN 'builtin' WHEN 'c' THEN 'libc' WHEN 'i' THEN 'icu' ELSE datlocprovider::text END,
		coalesce(datlocale, datcollate),
		datcollversion IS DISTINCT FROM pg_database_collation_actual_version(oid)
		FROM pg_database WHERE datname = current_database()`
	if err := db.QueryRowContext(ctx, query).Scan(&name, &encoding, &provider, &locale, &changed); err != nil {
		return err
	}

	switch {
	case encoding != "UTF8":
		return fmt.Errorf("the database %q has the encoding %s, and amplop needs UTF8, which is fixed when a database is made: make a new one with CREATE DATABASE <name> %s", name, encoding, databaseClauses)
	case provider == "builtin", provider == "libc" && locale == "C":
		// These sort by code point, which no update changes
		// (https://www.postgresql.org/docs/18/locale.html, 23.1.4).
		// PostgreSQL saves POSIX as C.
		return nil
	case !allowUnsafe:
		return fmt.Errorf("the database %q has the %s locale %s, whose sort order an update of the operating system can change, and amplop needs PostgreSQL's builtin C.UTF-8, which is fixed when a database is made: make a new one with CREATE DATABASE <name> %s. If your host makes the database for you, AMPLOP_DATABASE_ALLOW_UNSAFE_LOCALE=true accepts this one: read Migrations in backend/README.md first", name, provider, locale, databaseClauses)
	case changed:
		return fmt.Errorf("the sort order of the database %q may have changed with PostgreSQL's operating system, image, or ICU, so its indexes can miss rows: stop amplop and repair it as Migrations in backend/README.md says", name)
	}
	logger.LogAttrs(ctx, slog.LevelWarn, "the database's locale is not PostgreSQL's builtin C.UTF-8: after a change of PostgreSQL's operating system, image, or ICU, repair its indexes as Migrations in backend/README.md says, or they can miss rows")
	return nil
}

// upToDate reports whether an update by p, whose newest migration is newest,
// would change nothing in the database of pool, whose state is state. It
// changes nothing, and reads what each step of [program.update] would change.
// A failed look at the workflow tables counts as work, and lookErr is its
// error: tables of an older version, or e.g. a lost connection.
//
// DESIGN: it needs no lock: it reads what each step would change, and no later
// update undoes one of them. While an update runs, it also lets a release go
// on that this update is about to keep out, one older than the release before:
// the row of oldest_program, which keeps it out, is raised last. Within a major
// version the database only grows, so that release can run on it: a rule that
// https://github.com/akhdanfadh/amplop/issues/15 will check on each release.
func (p program) upToDate(ctx context.Context, pool *pgxpool.Pool, newest int64, state databaseState) (upToDate bool, lookErr error) {
	if checkUse(newest, p.installFirst, state) != nil || state.oldest.newestMigration < p.previous.newestMigration {
		return false, nil
	}
	lookErr = openWorkflowContext(ctx, pool, workflowTablesVerify, slog.New(slog.DiscardHandler))
	return lookErr == nil, lookErr
}

// waitError returns the error an update ends with when its wait for the
// migration lock failed with err, after a look at the workflow tables that
// failed with lookErr, or with nil.
func waitError(err, lookErr error) error {
	// PostgreSQL can end the update's session during the look, and then only
	// the look's error says why. The look can also have failed for tables of an
	// older version, with the session lost later, so the loss is named too. A
	// PostgreSQL that went silent instead gives errNoAnswer, which says so.
	if lookErr != nil && errors.Is(err, errUpdateSessionLost) {
		return fmt.Errorf("%w: check the workflow tables: %w", err, lookErr)
	}
	return err
}

// migrateFiles applies the pending migration files of provider and logs each
// to logger. applied is the number of the newest one the database had.
func migrateFiles(ctx context.Context, provider *goose.Provider, applied int64, logger *slog.Logger) error {
	results, err := provider.Up(ctx)
	if err != nil {
		return err
	}

	if len(results) == 0 {
		logUnchanged(ctx, newestMigration(provider), applied, logger)
	}
	for _, r := range results {
		logger.LogAttrs(ctx, slog.LevelInfo, "applied migration",
			slog.String("file", r.Source.Path), slog.Duration("duration", r.Duration))
	}

	return nil
}

// logUnchanged logs to logger that a program whose newest migration is newest
// has no file to apply to a database whose newest is applied.
func logUnchanged(ctx context.Context, newest, applied int64, logger *slog.Logger) {
	if applied > newest {
		logger.LogAttrs(ctx, slog.LevelInfo, "the database has migrations of a later release, and this release may run on it: nothing to apply")
		return
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "database up to date")
}

// migrateWorkflowTables creates or upgrades DBOS's workflow tables in the
// database of pool, in DBOS's default schema "dbos", to the version the
// linked SDK needs. DBOS logs to logger.
//
// NOTE: DBOS migrates on one connection at a time (v1.11.0, from its source,
// not documented), so pool's one session is enough. If it held two at once, it
// would wait for the second until workflowTablesTimeout.
//
// DESIGN: DBOS versions its own tables and ships their migrations inside the
// SDK, so they are not Goose files. Each SDK upgrade can bring new ones;
// [Migrate] applies them in the release migration like amplop's own.
func migrateWorkflowTables(ctx context.Context, pool *pgxpool.Pool, logger *slog.Logger) error {
	if err := openWorkflowContext(ctx, pool, workflowTablesMigrate, logger); err != nil {
		return fmt.Errorf("migrate workflow tables: %w", err)
	}

	// Logged after every run: DBOS does not report what it applied.
	logger.LogAttrs(ctx, slog.LevelInfo, workflowTablesDone)
	return nil
}

// workflowTablesMode is what [newWorkflowContext] does with the workflow
// tables.
type workflowTablesMode int

const (
	workflowTablesMigrate workflowTablesMode = iota
	workflowTablesVerify
)

// openWorkflowContext opens a DBOS context on pool, which migrates or checks
// the workflow tables as mode says, and closes it. pool stays open: DBOS
// closes only a pool it created (docs.dbos.dev, Go reference, Shutdown). It
// gives up after workflowTablesTimeout.
func openWorkflowContext(ctx context.Context, pool *pgxpool.Pool, mode workflowTablesMode, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, workflowTablesTimeout)
	defer cancel()

	dbosCtx, err := newWorkflowContext(ctx, pool, mode, logger)
	if err != nil {
		return err
	}
	return dbos.Shutdown(dbosCtx, dbosShutdownTimeout)
}

// newWorkflowContext opens a DBOS context on pool, which migrates or checks
// the workflow tables as mode says. It never launches; the caller shuts it
// down. Its calls end with ctx.
func newWorkflowContext(ctx context.Context, pool *pgxpool.Pool, mode workflowTablesMode, logger *slog.Logger) (dbos.Context, error) {
	// NOTE: dbos.Migrate takes only a URL, which would need the password
	// written into it (v1.11.0). DBOS documents NewContext as the
	// application's own migration (Go reference, NewClient); that it
	// migrates on a SystemDBPool is implied, not stated. TestMigrate checks
	// it on each upgrade.
	return dbos.NewContext(ctx, dbos.Config{
		AppName:            DBOSAppName,
		ApplicationVersion: dbosVersion,
		SystemDBPool:       pool,
		Logger:             logger,
		SkipMigrations:     mode == workflowTablesVerify,
	})
}

// DownTo undoes amplop's migrations above version on the database settings
// name; the workflow tables [Migrate] adds stay. Tests use it to build a
// database at an older version. It takes no lock, so it must not run
// beside [Migrate].
func DownTo(ctx context.Context, settings Settings, version int64) error {
	// Migrate's settings, for their connect timeout: a test database that
	// does not answer fails the test instead of hanging it.
	cfg, err := poolConfig(settings, migrateName)
	if err != nil {
		return err
	}

	db := stdlib.OpenDB(*cfg.ConnConfig)
	defer db.Close() //nolint:errcheck // Only releases the connection; DownTo reports its own result.

	provider, err := thisProgram.newProvider(db)
	if err != nil {
		return err
	}
	_, err = provider.DownTo(ctx, version)
	return err
}
