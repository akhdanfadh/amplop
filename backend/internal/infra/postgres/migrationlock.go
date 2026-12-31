package postgres

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/jackc/pgx/v5/stdlib"

	"amplop/internal/infra/postgres/sqlc"
	"amplop/internal/util/microtime"
)

const (
	// migrationLockID is the number of the migration lock, a session's
	// advisory lock. Every release keeps it, or two releases could update one
	// database at once. It is the one Goose's own locker takes
	// (lock.DefaultLockID, goose v3.28.0).
	migrationLockID int64 = 4097083626

	// lockRetryInterval is how often a waiting [Migrate] asks for the
	// migration lock.
	lockRetryInterval = time.Second

	// lockLogInterval is how often a waiting [Migrate] logs that it waits.
	lockLogInterval = 30 * time.Second

	// updateSessionLifetime is longer than any wait for the migration lock:
	// pgxpool replaces a connection older than its limit, an hour by default.
	updateSessionLifetime = 365 * 24 * time.Hour
)

// errUpdateSessionLost ends a [Migrate] whose session, and with it the
// migration lock if it had it, is gone.
var errUpdateSessionLost = errors.New("the update's connection to the database ended, so the update stopped")

// errNoAnswer ends a [Migrate] that waits for the migration lock on a
// PostgreSQL that has gone silent.
var errNoAnswer = fmt.Errorf("PostgreSQL did not answer for %v while the update waited for the migration lock, so the update stopped", lockAnswerTimeout)

// openUpdateSession connects to the database cfg names with one session,
// which the pool never replaces: once it ends, every use of the pool fails.
// It refuses a server of another PostgreSQL major than neededMajor.
// No pool setting in the address can replace or add a session.
//
// DESIGN: this session holds the migration lock and does the whole update,
// amplop's files and DBOS's tables, so nothing is written once the lock is
// gone. On a session of its own the lock could end first, and the next update
// would run beside this one: a file would be applied twice, or DBOS's version
// would go back, which can block every later start.
//
// NOTE: a Go migration without a transaction would wait here for ever: Goose
// runs it on a second connection (goose v3.28.0, from its source). amplop's
// migrations are SQL files.
func openUpdateSession(ctx context.Context, cfg *pgxpool.Config, neededMajor int) (*pgxpool.Pool, error) {
	// One, not more: the pool's health check takes the idle connection for a
	// moment, and a statement would then open a second one, which is refused
	// (pgx v5.13.0, from its source).
	cfg.MaxConns = 1
	// None opened in the background: when its setup fails, pgxpool drops the
	// reason, and the start would report a lost connection instead.
	cfg.MinConns, cfg.MinIdleConns = 0, 0
	cfg.MaxConnLifetime, cfg.MaxConnIdleTime = updateSessionLifetime, updateSessionLifetime
	// A ping finds a dead connection to replace it, and this one is never
	// replaced: the next statement reports the loss itself.
	cfg.ShouldPing = func(context.Context, pgxpool.ShouldPingParams) bool { return false }

	// Refuse every connection after the first.
	var opened atomic.Bool
	cfg.BeforeConnect = func(context.Context, *pgx.ConnConfig) error {
		if opened.Load() {
			return errUpdateSessionLost
		}
		return nil
	}
	return connect(ctx, cfg, func(ctx context.Context, conn *pgx.Conn) error {
		opened.Store(true)
		// Before the settings: an older PostgreSQL lacks some of them, e.g. 13
		// has no client_connection_check_interval, and would stop the update
		// with a query's error that does not say what to do.
		if err := checkPostgresMajor(ctx, conn, neededMajor); err != nil {
			return err
		}
		if err := prepareDBOSConn(ctx, conn); err != nil {
			return err
		}
		return endWithClient(ctx, conn)
	})
}

// endWithClient makes PostgreSQL end conn's session, and a statement it runs,
// soon after the machine at the other end vanished.
//
// DESIGN: an update waits for the migration lock without a limit, so a holder
// that is gone must lose it.
func endWithClient(ctx context.Context, conn *pgx.Conn) error {
	queries := sqlc.New(conn)
	if err := queries.SetKeepalives(ctx); err != nil {
		return err
	}
	return queries.SetClientCheck(ctx)
}

// withQueries runs run with the queries on a session of db.
func withQueries(ctx context.Context, db *sql.DB, run func(*sqlc.Queries) error) error {
	conn, err := db.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close() //nolint:errcheck // Only gives the connection back; run reports its own result.
	return conn.Raw(func(driverConn any) error {
		return run(sqlc.New(driverConn.(*stdlib.Conn).Conn()))
	})
}

// tryMigrationLock asks for the migration lock on db's one session once, and
// returns whether it got it.
func tryMigrationLock(ctx context.Context, db *sql.DB) (held bool, err error) {
	err = withQueries(ctx, db, func(queries *sqlc.Queries) error {
		held, err = queries.TryMigrationLock(ctx, migrationLockID)
		return err
	})
	return held, err
}

// waitForMigrationLock asks for the migration lock on db's one session until
// it gets it or ctx ends, or PostgreSQL leaves a question unanswered, which
// returns errNoAnswer. It logs to logger at once, and then every
// lockLogInterval, that it waits, and says nothing while nobody holds the lock.
func waitForMigrationLock(ctx context.Context, db *sql.DB, logger *slog.Logger) error {
	start := microtime.Now()
	retry := time.NewTicker(lockRetryInterval)
	defer retry.Stop()

	for nextLine := time.Duration(0); ; {
		// Rounded before it is compared: two readings of microtime can be a
		// microsecond off, and a line that falls short waits for the next try.
		if waited := microtime.Now().Sub(start).Round(time.Second); waited >= nextLine {
			logged, err := answerInTime(ctx, func(ctx context.Context) (bool, error) {
				return logWait(ctx, db, logger, waited)
			})
			if err != nil {
				return err
			}
			// Only a line that was logged puts off the next one: when the
			// holder has just let go, another session may take the lock before
			// the next try. Counted from now: a try that took minutes is
			// followed by one line, not by all that were due.
			if logged {
				nextLine = waited.Truncate(lockLogInterval) + lockLogInterval
			}
		}

		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-retry.C:
		}
		held, err := answerInTime(ctx, func(ctx context.Context) (bool, error) {
			return tryMigrationLock(ctx, db)
		})
		if err != nil || held {
			return err
		}
	}
}

// answerInTime returns what ask returns, or errNoAnswer when ask fails after
// lockAnswerTimeout. When ctx ends first, the error is ctx's.
//
// DESIGN: the wait has no limit, so without one here an update whose PostgreSQL
// hangs, or whose network drops every packet, would stand still for many
// minutes without a log line, and look like one that waits. The reads before
// the wait and the update after it have no such limit
// (https://github.com/akhdanfadh/amplop/issues/276 tracks it).
func answerInTime(ctx context.Context, ask func(context.Context) (bool, error)) (bool, error) {
	ctx, cancel := context.WithTimeoutCause(ctx, lockAnswerTimeout, errNoAnswer)
	defer cancel()
	answer, err := ask(ctx)
	if err != nil && errors.Is(context.Cause(ctx), errNoAnswer) {
		return false, errNoAnswer
	}
	return answer, err
}

// logWait logs to logger that an update has waited for the migration lock for
// waited, and who holds it: a backup holds it in shared mode, an update in
// exclusive mode. It logs nothing when the holder has just let go, and returns
// whether it logged.
func logWait(ctx context.Context, db *sql.DB, logger *slog.Logger, waited time.Duration) (logged bool, err error) {
	// pg_locks shows the lock's 64-bit number in two columns
	// (https://www.postgresql.org/docs/18/view-pg-locks.html). The query stands
	// here and not in queries/: SQLC finds pg_locks only as
	// pg_catalog.pg_locks (v1.31.1), and querylint refuses a table no migration
	// makes.
	const query = `SELECT coalesce(max(CASE l.mode WHEN 'ShareLock' THEN 'a backup' ELSE 'an update' END), ''),
			coalesce(string_agg(DISTINCT a.application_name, ', '), '')
		FROM pg_locks l JOIN pg_stat_activity a USING (pid)
		WHERE l.locktype = 'advisory' AND l.objsubid = 1 AND l.granted
			AND l.database = (SELECT oid FROM pg_database WHERE datname = current_database())
			AND l.classid::bigint = $1::bigint >> 32 AND l.objid::bigint = $1::bigint & 4294967295`
	var holder, session string
	if err := db.QueryRowContext(ctx, query, migrationLockID).Scan(&holder, &session); err != nil {
		return false, err
	}
	if holder == "" {
		return false, nil
	}
	logger.LogAttrs(ctx, slog.LevelInfo, "waiting for the migration lock",
		slog.String("held_by", holder), slog.String("session", session), slog.Duration("waited", waited))
	return true, nil
}

// releaseMigrationLock lets go of the migration lock on db's one session,
// waiting up to releaseTimeout.
func releaseMigrationLock(db *sql.DB) {
	// Not the update's context: a cancelled one still lets go of the lock.
	ctx, cancel := context.WithTimeout(context.Background(), releaseTimeout)
	defer cancel()

	// Unlock before the session closes: a pooler may keep PostgreSQL's session
	// open for its next client. The error is no failure of the update: where no
	// pooler stands between, closing frees the lock too.
	_ = withQueries(ctx, db, func(queries *sqlc.Queries) error {
		return queries.ReleaseMigrationLock(ctx, migrationLockID)
	})
}
