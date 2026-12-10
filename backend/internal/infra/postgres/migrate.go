package postgres

import (
	"context"
	"database/sql"
	"embed"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/pressly/goose/v3/lock"

	"amplop/internal/infra/logging"
)

// migrations holds the SQL files Goose applies, ordered by their number
// prefix, e.g. 00002_create_users.sql. They are built into the binary.
//
//go:embed migrations/*.sql
var migrations embed.FS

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
	// tables on, unless the URL sets pool_max_conns: DBOS migrates on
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

// Migrate applies every pending migration to the database at url: amplop's
// own files, then the workflow tables DBOS keeps in the "dbos" schema. It
// logs what it applied to logger and returns the first error, joined with
// any error releasing the lock.
//
// DESIGN: DBOS takes no lock while migrating its tables, and two runs at once
// fail on each other's CREATE. One PostgreSQL lock covers both steps, so a
// second Migrate on the same database waits, then finds nothing to do.
func Migrate(ctx context.Context, url string, logger *slog.Logger) (err error) {
	// 1. Open a database/sql handle. Goose needs database/sql; the same
	// settings as Open give it the same connect timeout and a name.
	cfg, err := poolConfig(url, migrateName)
	if err != nil {
		return err
	}

	db := stdlib.OpenDB(*cfg.ConnConfig)
	defer db.Close() //nolint:errcheck // Only releases the connection; the migration reports its own result.

	// 2. Take the migration lock, held until both migrations finish.
	unlock, err := lockMigrations(ctx, db)
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, unlock()) }()

	// 3. Apply amplop's files, then the workflow tables.
	if err := migrateFiles(ctx, db, logger); err != nil {
		return err
	}
	return migrateWorkflowTables(ctx, url, logger)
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
		// Not ctx: a cancelled Migrate still releases the lock.
		err := locker.SessionUnlock(context.WithoutCancel(ctx), conn)
		return errors.Join(err, conn.Close())
	}, nil
}

// migrateFiles applies amplop's pending migration files on db and logs each
// to logger.
func migrateFiles(ctx context.Context, db *sql.DB, logger *slog.Logger) error {
	provider, err := newProvider(db)
	if err != nil {
		return err
	}

	results, err := provider.Up(ctx)
	if err != nil {
		return err
	}

	if len(results) == 0 {
		logger.LogAttrs(ctx, slog.LevelInfo, "database up to date")
	}
	for _, r := range results {
		logger.LogAttrs(ctx, slog.LevelInfo, "applied migration",
			slog.String("file", r.Source.Path), slog.Duration("duration", r.Duration))
	}

	return nil
}

// migrateWorkflowTables creates or upgrades DBOS's workflow tables at url,
// in its default schema "dbos", to the version the linked SDK needs, on a
// pool of its own. DBOS logs to logger.
//
// DESIGN: DBOS versions its own tables and ships their migrations inside the
// SDK, so they are not Goose files. Each SDK upgrade can bring new ones;
// [Migrate] applies them in the release migration like amplop's own.
func migrateWorkflowTables(ctx context.Context, url string, logger *slog.Logger) error {
	ctx, cancel := context.WithTimeout(ctx, workflowTablesTimeout)
	defer cancel()

	pool, err := OpenDBOS(ctx, url, migrateName, workflowTablesPoolSize)
	if err != nil {
		return fmt.Errorf("migrate workflow tables: %w", err)
	}
	// DBOS closes only a pool it created (docs.dbos.dev, Go reference,
	// Shutdown).
	defer pool.Close()

	// NOTE: dbos.Migrate opens a pool of its own, without the idle
	// transaction limit OpenDBOS sets. DBOS documents NewContext as the
	// application's own migration (Go reference, NewClient); that it
	// migrates on a SystemDBPool is implied, not stated. TestMigrate checks
	// it on each upgrade.
	dbosCtx, err := dbos.NewContext(ctx, dbos.Config{
		AppName:            dbosAppName,
		ApplicationVersion: dbosVersion,
		SystemDBPool:       pool,
		// DBOS logs the pool's URL, hiding only a password written before
		// the host.
		Logger: logging.WithoutAttrs(logger, "database_url"),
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

// DownTo undoes amplop's migrations above version on the database at url;
// the workflow tables [Migrate] adds stay. Tests use it to build a
// database at an older version. It takes no lock, so it must not run
// beside [Migrate].
func DownTo(ctx context.Context, url string, version int64) error {
	// Migrate's settings, for their connect timeout: a test database that
	// does not answer fails the test instead of hanging it.
	cfg, err := poolConfig(url, migrateName)
	if err != nil {
		return err
	}

	db := stdlib.OpenDB(*cfg.ConnConfig)
	defer db.Close() //nolint:errcheck // Only releases the connection; DownTo reports its own result.

	provider, err := newProvider(db)
	if err != nil {
		return err
	}
	_, err = provider.DownTo(ctx, version)
	return err
}

// newProvider reads the embedded migrations. It takes no lock: [Migrate]
// holds one around it.
func newProvider(db *sql.DB) (*goose.Provider, error) {
	dir, err := fs.Sub(migrations, "migrations")
	if err != nil {
		return nil, err
	}

	return goose.NewProvider(goose.DialectPostgres, db, dir)
}
