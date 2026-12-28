package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"
)

const (
	// A waiting [Migrate] checks the lock every second for up to 5 minutes:
	// longer than the workflow tables may take, plus amplop's files.
	lockRetrySeconds = 1
	lockRetries      = 300

	// workflowTablesTimeout bounds the workflow tables' migration, as DBOS
	// does by default when it migrates at startup. DBOS retries a lost
	// connection without limit, which would leave a release hanging.
	workflowTablesTimeout = 2 * time.Minute

	// migrateName is what migrate's connections show as in
	// pg_stat_activity.
	migrateName = "amplop migrate"

	// workflowTablesPoolSize is the size of the pool DBOS migrates its
	// tables on, unless the address sets pool_max_conns: DBOS migrates on
	// one connection at a time.
	workflowTablesPoolSize = 4

	// dbosAppName is the AppName DBOS requires to open a context. It need
	// not match dbosutil's, which this package cannot import: a context
	// that never launches records no workflow.
	dbosAppName = "amplop"

	// dbosVersion is any fixed application version: a context that never
	// launches records no workflow, and without one DBOS reads the whole
	// binary to compute its own.
	dbosVersion = "1"

	// dbosShutdownTimeout bounds each stage of the shutdown of a DBOS
	// context that never launched, which has nothing running to wait for.
	dbosShutdownTimeout = time.Second
)

// Migrate applies every pending migration to the database settings names:
// amplop's own files, then the workflow tables DBOS keeps in the "dbos"
// schema. It logs what it applied to logger and returns the first error,
// joined with any error releasing the lock. It changes nothing in a
// database whose encoding or locale amplop cannot rely on, one that a later
// release keeps this one out of, one whose first install a release with more
// migrations began and no release finished, and one that skipped a release it
// needed first, and returns an error that says what to do. Once all is
// applied, it saves which release is now the oldest that may run on the
// database.
//
// DESIGN: DBOS takes no lock while migrating its tables, and two runs at once
// fail on each other's CREATE. One PostgreSQL lock covers both steps, so a
// second Migrate on the same database waits, then finds nothing to do.
func Migrate(ctx context.Context, settings Settings, logger *slog.Logger) error {
	return thisProgram.migrate(ctx, settings, logger)
}

// migrate is [Migrate] as p runs it.
func (p program) migrate(ctx context.Context, settings Settings, logger *slog.Logger) (err error) {
	// 1. Open a database/sql handle. Goose needs database/sql; the same
	// settings as Open give it the same connect timeout and a name.
	cfg, err := poolConfig(settings, migrateName)
	if err != nil {
		return err
	}

	db := stdlib.OpenDB(*cfg.ConnConfig)
	defer db.Close() //nolint:errcheck // Only releases the connection; the migration reports its own result.

	// 2. Refuse a database whose encoding or locale amplop cannot rely on,
	// before anything is written to it.
	if err := checkLocale(ctx, db, settings.AllowUnsafeLocale, logger); err != nil {
		return err
	}

	// 3. Take the migration lock, held until both migrations finish.
	unlock, err := lockMigrations(ctx, db)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	// 4. Update the database, or refuse it, under the lock: another copy may
	// have updated it while this one waited.
	return p.update(ctx, db, settings, logger)
}

// update refuses a database p may not update and brings any other up to
// date: db and settings name the same one. The caller holds the migration
// lock.
func (p program) update(ctx context.Context, db *sql.DB, settings Settings, logger *slog.Logger) error {
	// 1. Refuse before anything is written.
	provider, err := p.newProvider(db)
	if err != nil {
		return err
	}
	state, err := readState(ctx, db)
	if err != nil {
		return err
	}
	if err := checkUpdate(newestMigration(provider), p.installFirst, state); err != nil {
		return err
	}

	// 2. Apply amplop's files, then the workflow tables.
	if err := migrateFiles(ctx, provider, state.applied, logger); err != nil {
		return err
	}
	if err := migrateWorkflowTables(ctx, settings, logger); err != nil {
		return err
	}

	// 3. Raise the oldest program last: its row says that a release finished
	// updating the database.
	if err := p.raiseOldestProgram(ctx, db); err != nil {
		return fmt.Errorf("save the oldest release that may run on the database: %w", err)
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
	// Nothing refuses another PostgreSQL major yet: 17 passes, and 16 fails
	// here for want of datlocale
	// (https://github.com/akhdanfadh/amplop/issues/14 tracks the refusal).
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

// lockMigrations takes Goose's PostgreSQL lock on a connection of db,
// waiting for another [Migrate] to finish. It returns the function that
// releases the lock and the connection.
func lockMigrations(ctx context.Context, db *sql.DB) (func() error, error) {
	// Goose's default 5-second retry would delay a waiting Migrate
	// needlessly.
	locker, err := lock.NewPostgresSessionLocker(lock.WithLockTimeout(lockRetrySeconds, lockRetries))
	if err != nil {
		return nil, err
	}

	conn, err := db.Conn(ctx)
	if err != nil {
		return nil, err
	}
	if err := locker.SessionLock(ctx, conn); err != nil {
		return nil, errors.Join(err, conn.Close())
	}

	return func() error {
		// Not ctx: a cancelled Migrate still releases the lock. It has no time
		// limit, so a database that goes silent keeps a stop waiting
		// (https://github.com/akhdanfadh/amplop/issues/13).
		err := locker.SessionUnlock(context.WithoutCancel(ctx), conn)
		return errors.Join(err, conn.Close())
	}, nil
}

// migrateFiles applies the pending migration files of provider and logs each
// to logger. applied is the number of the newest one the database had.
func migrateFiles(ctx context.Context, provider *goose.Provider, applied int64, logger *slog.Logger) error {
	results, err := provider.Up(ctx)
	if err != nil {
		return err
	}

	switch {
	case applied > newestMigration(provider):
		logger.LogAttrs(ctx, slog.LevelInfo, "the database has migrations of a later release, and this release may run on it: nothing to apply")
	case len(results) == 0:
		logger.LogAttrs(ctx, slog.LevelInfo, "database up to date")
	}
	for _, r := range results {
		logger.LogAttrs(ctx, slog.LevelInfo, "applied migration",
			slog.String("file", r.Source.Path), slog.Duration("duration", r.Duration))
	}

	return nil
}

// migrateWorkflowTables creates or upgrades DBOS's workflow tables in the
// database settings names, in DBOS's default schema "dbos", to the version
// the linked SDK needs, on a pool of its own. DBOS logs to logger.
//
// DESIGN: DBOS versions its own tables and ships their migrations inside the
// SDK, so they are not Goose files. Each SDK upgrade can bring new ones;
// [Migrate] applies them in the release migration like amplop's own.
func migrateWorkflowTables(ctx context.Context, settings Settings, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, workflowTablesTimeout)
	defer cancel()

	// Not [OpenDBOS], which refuses a database whose update is not finished.
	pool, err := connectDBOS(ctx, settings, migrateName, workflowTablesPoolSize)
	if err != nil {
		return fmt.Errorf("migrate workflow tables: %w", err)
	}
	// DBOS closes only a pool it created (docs.dbos.dev, Go reference,
	// Shutdown).
	defer pool.Close()

	// NOTE: dbos.Migrate takes only a URL, which would need the password
	// written into it (v1.11.0). DBOS documents NewContext as the
	// application's own migration (Go reference, NewClient); that it
	// migrates on a SystemDBPool is implied, not stated. TestMigrate checks
	// it on each upgrade.
	dbosCtx, err := dbos.NewContext(ctx, dbos.Config{
		AppName:            dbosAppName,
		ApplicationVersion: dbosVersion,
		SystemDBPool:       pool,
		Logger:             logger,
	})
	if err != nil {
		return fmt.Errorf("migrate workflow tables: %w", err)
	}
	if err := dbos.Shutdown(dbosCtx, dbosShutdownTimeout); err != nil {
		return fmt.Errorf("migrate workflow tables: %w", err)
	}

	// Logged after every run: DBOS does not report what it applied.
	logger.LogAttrs(ctx, slog.LevelInfo, "workflow tables up to date")
	return nil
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
