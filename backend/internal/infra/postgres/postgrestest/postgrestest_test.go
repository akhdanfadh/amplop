package postgrestest_test

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), nil, logger)
		},
		DownTo: func(ctx context.Context, dbURL string, version int64) error {
			return postgres.DownTo(ctx, databaseSettings(dbURL), version)
		},
		MaxConnections: maxConnections,
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// maxConnections is a value other than PostgreSQL's default of 100, so
// [TestMainMaxConnections] sees it applied.
const maxConnections = 150

// The template stays closed to connections: PostgreSQL refuses to copy a
// template another session is connected to, so one would fail every copy.
func TestMainClosesTemplate(t *testing.T) {
	conn := connect(t, postgrestest.Empty(t))

	var allowed bool
	err := conn.QueryRow(t.Context(), "SELECT datallowconn FROM pg_database WHERE datname = $1", postgrestest.TemplateName).Scan(&allowed)

	require.NoError(t, err)
	assert.False(t, allowed)
}

// PostgreSQL ends a lock wait at twice the helpers' time limit, two
// minutes, so a wait no helper watches fails by name instead of hanging
// the package.
func TestMainLockTimeout(t *testing.T) {
	conn := connect(t, postgrestest.Migrated(t))

	var value string
	require.NoError(t, conn.QueryRow(t.Context(), "SHOW lock_timeout").Scan(&value))

	assert.Equal(t, "2min", value)
}

// PostgreSQL starts with the max_connections the package's TestMain asks
// for, so a package whose tests run side by side has room for their pools.
func TestMainMaxConnections(t *testing.T) {
	conn := connect(t, postgrestest.Migrated(t))

	var value string
	require.NoError(t, conn.QueryRow(t.Context(), "SHOW max_connections").Scan(&value))

	assert.Equal(t, fmt.Sprint(maxConnections), value)
}

// A copy of a template holds what its fill saved, each copy is its own,
// and the template is closed to connections, which PostgreSQL needs to
// copy it.
func TestNewTemplate(t *testing.T) {
	tmpl, err := postgrestest.NewTemplate(t.Context(), func(url string) error {
		conn, err := pgx.Connect(t.Context(), url)
		if err != nil {
			return err
		}
		defer conn.Close(context.Background())
		_, err = conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('alex@example.com', 'hash', 'member', now())")
		return err
	})
	require.NoError(t, err)

	first, second := connect(t, tmpl.Copy(t)), connect(t, tmpl.Copy(t))
	_, err = first.Exec(t.Context(), "DELETE FROM users")
	require.NoError(t, err)

	assert.Equal(t, int64(0), count(t, first, "SELECT count(*) FROM users"))
	assert.Equal(t, int64(1), count(t, second, "SELECT count(*) FROM users"))
	var allowed bool
	err = second.QueryRow(t.Context(), "SELECT datallowconn FROM pg_database WHERE datname = $1", postgrestest.DatabaseName(tmpl)).Scan(&allowed)
	require.NoError(t, err)
	assert.False(t, allowed)
}

// A failing fill returns its error and leaves no database behind.
func TestNewTemplateFillFails(t *testing.T) {
	failed := errors.New("fill failed")
	var name string

	_, err := postgrestest.NewTemplate(t.Context(), func(url string) error {
		conn := connect(t, url)
		require.NoError(t, conn.QueryRow(t.Context(), "SELECT current_database()").Scan(&name))
		return failed
	})

	require.ErrorIs(t, err, failed)
	conn := connect(t, postgrestest.Migrated(t))
	assert.Equal(t, int64(0), count(t, conn, "SELECT count(*) FROM pg_database WHERE datname = '"+name+"'"))
}

// A migrated database has amplop's tables and the workflow tables, and
// each test's database is its own.
func TestMigrated(t *testing.T) {
	first, second := connect(t, postgrestest.Migrated(t)), connect(t, postgrestest.Migrated(t))

	_, err := first.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('alex@example.com', 'hash', 'member', now())")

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
// ones: migration 2 creates users, and 6 connected_accounts.
func TestMigratedTo(t *testing.T) {
	conn := connect(t, postgrestest.MigratedTo(t, 2))

	var version int64
	err := conn.QueryRow(t.Context(), "SELECT max(version_id) FROM goose_db_version").Scan(&version)

	require.NoError(t, err)
	assert.Equal(t, int64(2), version)
	assert.Equal(t, int64(1), count(t, conn, "SELECT count(*) FROM pg_tables WHERE tablename = 'users'"))
	assert.Equal(t, int64(0), count(t, conn, "SELECT count(*) FROM pg_tables WHERE tablename = 'connected_accounts'"))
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

// [postgrestest.Blocked] returns only once op waits, and its channel gives
// op's result once the lock is free. One that returned early would let
// every locking test release its lock before the other query reached it,
// and pass without testing anything.
func TestBlocked(t *testing.T) {
	// Given a transaction holding the one user's row.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	waiter, observer := connect(t, url), connect(t, url)
	holderPID, waiterPID := holder.Conn().PgConn().PID(), waiter.PgConn().PID()

	// When another connection asks for the row, after a pause that gives
	// a Blocked that returns early the time to return.
	done := postgrestest.Blocked(t, observer, askUserRow(t, waiter, 300*time.Millisecond), "the second read did not wait")

	// Then the read waits for the holder when Blocked returns, and goes on
	// once the row is free.
	var blocked bool
	err := observer.QueryRow(t.Context(), "SELECT $1::int = ANY (pg_blocking_pids($2))", holderPID, waiterPID).Scan(&blocked)
	require.NoError(t, err)
	assert.True(t, blocked, "Blocked returned before the read waited")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, <-done)
}

// [postgrestest.Blocked] counts the queries already waiting when op
// starts, and returns only once op waits too. One that counted the
// earlier wait would return before op waited, so a test that holds two
// waiters would release its lock before the second reached it.
func TestBlockedNewWaits(t *testing.T) {
	// Given a read waiting for a held row.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	observer := connect(t, url)
	firstDone := postgrestest.Blocked(t, observer, askUserRow(t, connect(t, url), 0), "the first read did not wait")
	second := connect(t, url)

	// When a second read asks for the row, after a pause that gives a
	// Blocked that counts the first read the time to return.
	secondDone := postgrestest.Blocked(t, observer, askUserRow(t, second, 300*time.Millisecond), "the second read did not wait")

	// Then the second read waits when Blocked returns, behind the holder or
	// the first read.
	var blocked bool
	err := observer.QueryRow(t.Context(), "SELECT cardinality(pg_blocking_pids($1)) > 0", second.PgConn().PID()).Scan(&blocked)
	require.NoError(t, err)
	assert.True(t, blocked, "Blocked returned before the second read waited")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, <-firstDone)
	require.NoError(t, <-secondDone)
}

// [postgrestest.Blocked] returns once op waits even when a query that
// waited before op started stops waiting meanwhile. One that compared how
// many queries wait would see one waiting before and one while op waits,
// and fail a test whose op does wait.
func TestBlockedEarlierWaiterGoes(t *testing.T) {
	// Given a read waiting for the first of two held locks.
	url := postgrestest.Migrated(t)
	first, second := holdAdvisoryLock(t, url, 1), holdAdvisoryLock(t, url, 2)
	observer := connect(t, url)
	firstDone := postgrestest.Blocked(t, observer, askAdvisoryLock(t, connect(t, url), 1), "the first read did not wait")
	waiter := connect(t, url)

	// When op lets the first lock go, waits until that read has its lock,
	// and asks for the second.
	secondDone := postgrestest.Blocked(t, observer, func() error {
		if err := first.Rollback(t.Context()); err != nil {
			return err
		}
		if err := <-firstDone; err != nil {
			return err
		}
		return askAdvisoryLock(t, waiter, 2)()
	}, "op did not wait for the second lock")

	// Then op waits for the second lock when Blocked returns, and goes on
	// once it is free.
	var blocked bool
	err := observer.QueryRow(t.Context(), "SELECT cardinality(pg_blocking_pids($1)) > 0", waiter.PgConn().PID()).Scan(&blocked)
	require.NoError(t, err)
	assert.True(t, blocked, "Blocked returned before op waited")
	require.NoError(t, second.Rollback(t.Context()))
	require.NoError(t, <-secondDone)
}

// [postgrestest.Blocked] fails at once when op ends without waiting,
// naming op's error, rather than when its time limit passes: an operation
// that took no lock fails the test the moment it shows it.
func TestBlockedEnded(t *testing.T) {
	observer := connect(t, postgrestest.Migrated(t))
	refused := errors.New("refused by the test")
	test := &failureRecorder{TB: t}

	done := postgrestest.Blocked(test, observer, func() error { return refused }, "the op did not wait")

	assert.True(t, test.failed, "Blocked passed an op that ended without waiting")
	assert.Contains(t, test.message(), "op ended without waiting for a lock; it returned refused by the test")
	assert.Contains(t, test.message(), "the op did not wait")
	require.ErrorIs(t, <-done, refused, "the channel still gives op's error")
}

// [postgrestest.Blocked] fails when op neither ends nor waits for a lock
// within its time limit, and lists what the database's sessions do. A
// read waiting in another database does not count: one that let the test
// go on would let a locking test pass without its transactions
// overlapping. Nor does a transaction that holds a row.
func TestBlockedHangs(t *testing.T) {
	// Given a held row that nothing asks for, a read waiting for a row held
	// in another database, and a connection to the test's database for a
	// sleep the test can stop.
	url := postgrestest.Migrated(t)
	holdUserRow(t, url)
	other := postgrestest.Migrated(t)
	otherHolder := holdUserRow(t, other)
	otherDone := postgrestest.Blocked(t, connect(t, other), askUserRow(t, connect(t, other), 0), "the other database's read did not wait")
	sleeper, observer := connect(t, url), connect(t, url)
	stop, cancel := context.WithCancel(t.Context())
	postgrestest.SetTimeLimit(t, 300*time.Millisecond)
	test := &failureRecorder{TB: t}

	// When Blocked runs a sleep that lasts until the test stops it.
	done := postgrestest.Blocked(test, observer, func() error {
		_, err := sleeper.Exec(stop, "SELECT pg_sleep(60)")
		return err
	})

	// Then it fails, listing the sleeping query.
	assert.True(t, test.failed, "Blocked passed with no query waiting in its database")
	assert.Contains(t, test.message(), "op neither ended nor waited for a lock in 300ms")
	assert.Contains(t, test.message(), "SELECT pg_sleep(60)")
	cancel()
	require.Error(t, <-done)
	require.NoError(t, otherHolder.Commit(t.Context()))
	require.NoError(t, <-otherDone)
}

// [postgrestest.NotBlocked] passes an op that ends without waiting for a
// lock and returns its error, even while another query waits from before
// it started.
func TestNotBlocked(t *testing.T) {
	// Given a read waiting for a held row.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	observer := connect(t, url)
	readDone := postgrestest.Blocked(t, observer, askUserRow(t, connect(t, url), 0), "the read did not wait")
	other := connect(t, url)
	refused := errors.New("refused by the test")
	test := &failureRecorder{TB: t}

	// When NotBlocked runs a query that takes no lock.
	err := postgrestest.NotBlocked(test, observer, func() error {
		if _, err := other.Exec(t.Context(), "SELECT count(*) FROM users"); err != nil {
			return err
		}
		return refused
	})

	// Then it passes and returns the op's error.
	assert.False(t, test.failed, test.message())
	require.ErrorIs(t, err, refused)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, <-readDone)
}

// [postgrestest.NotBlocked] fails at once when op waits for a lock, and
// lists what the database's sessions do, rather than when its time limit
// passes. One that let the test go on would pass an operation that waits
// for a lock it must not need.
func TestNotBlockedWaits(t *testing.T) {
	// Given a held row.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	observer := connect(t, url)
	ask := askUserRow(t, connect(t, url), 0)
	asked := make(chan error, 1)
	test := &failureRecorder{TB: t}

	// When NotBlocked runs a read of it.
	err := postgrestest.NotBlocked(test, observer, func() error {
		err := ask()
		asked <- err
		return err
	}, "the read waited")

	// Then it fails, saying the read waited, before the row is free.
	assert.True(t, test.failed, "NotBlocked passed an op that waited for a lock")
	require.Error(t, err)
	assert.Contains(t, test.message(), "a query waited for a lock while op ran: session")
	assert.Contains(t, test.message(), "was not waiting when op started")
	assert.Contains(t, test.message(), "waiting for Lock/transactionid")
	assert.Contains(t, test.message(), "the read waited")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, <-asked)
}

// [postgrestest.NotBlocked] fails when op waits even as a query that
// waited before op started stops waiting. One that compared how many
// queries wait would see one waiting before and one while op waits, and
// pass an operation that waits for a lock it must not need.
func TestNotBlockedEarlierWaiterGoes(t *testing.T) {
	// Given a read waiting for the first of two held locks.
	url := postgrestest.Migrated(t)
	first, second := holdAdvisoryLock(t, url, 1), holdAdvisoryLock(t, url, 2)
	observer := connect(t, url)
	firstDone := postgrestest.Blocked(t, observer, askAdvisoryLock(t, connect(t, url), 1), "the first read did not wait")
	ask := askAdvisoryLock(t, connect(t, url), 2)
	asked := make(chan error, 1)
	test := &failureRecorder{TB: t}

	// When NotBlocked runs an op that lets the first lock go, waits until
	// that read has its lock, and asks for the second.
	err := postgrestest.NotBlocked(test, observer, func() error {
		if err := first.Rollback(t.Context()); err != nil {
			return err
		}
		if err := <-firstDone; err != nil {
			return err
		}
		err := ask()
		asked <- err
		return err
	}, "op waited for the second lock")

	// Then it fails, saying op waited, before the second lock is free.
	assert.True(t, test.failed, "NotBlocked passed an op that waited for a lock")
	require.Error(t, err)
	assert.Contains(t, test.message(), "a query waited for a lock while op ran")
	require.NoError(t, second.Rollback(t.Context()))
	require.NoError(t, <-asked)
}

// [postgrestest.NotBlocked] fails when op neither ends nor waits for a
// lock within its time limit, and lists what the database's sessions do.
func TestNotBlockedHangs(t *testing.T) {
	// Given a connection for a sleep the test can stop.
	url := postgrestest.Migrated(t)
	sleeper, observer := connect(t, url), connect(t, url)
	stop, cancel := context.WithCancel(t.Context())
	slept := make(chan error, 1)
	postgrestest.SetTimeLimit(t, 300*time.Millisecond)
	test := &failureRecorder{TB: t}

	// When NotBlocked runs a sleep that lasts until the test stops it.
	err := postgrestest.NotBlocked(test, observer, func() error {
		_, err := sleeper.Exec(stop, "SELECT pg_sleep(60)")
		slept <- err
		return err
	})

	// Then it fails as a hang, listing the sleeping query.
	assert.True(t, test.failed, "NotBlocked passed an op that never ended")
	require.Error(t, err)
	assert.Contains(t, test.message(), "op neither ended nor waited for a lock in 300ms")
	assert.Contains(t, test.message(), "SELECT pg_sleep(60)")
	cancel()
	require.Error(t, <-slept)
}

// [postgrestest.HoldInCallback] returns while run's callback holds its
// lock, so another query waits for it, and finish lets run go on and
// returns run's error, the same on every call.
func TestHoldInCallback(t *testing.T) {
	// Given a user's row.
	url := postgrestest.Migrated(t)
	conn := connect(t, url)
	_, err := conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('alex@example.com', 'hash', 'member', now())")
	require.NoError(t, err)
	refused := errors.New("refused by the test")

	// When HoldInCallback runs a transaction that locks the row and pauses.
	finish := postgrestest.HoldInCallback(t, connect(t, url), func(pause func() error) error {
		return pgx.BeginFunc(t.Context(), conn, func(tx pgx.Tx) error {
			if _, err := tx.Exec(t.Context(), "SELECT id FROM users FOR UPDATE"); err != nil {
				return err
			}
			if err := pause(); err != nil {
				return err
			}
			return refused
		})
	})

	// Then a read of the row waits until finish, which returns run's error.
	readDone := postgrestest.Blocked(t, connect(t, url), askUserRow(t, connect(t, url), 0), "the read did not wait for the held row")
	require.ErrorIs(t, finish(), refused)
	require.ErrorIs(t, finish(), refused)
	require.NoError(t, postgrestest.Receive(t, readDone, "the read still waits"))
}

// [postgrestest.HoldInCallback] fails when run ends without calling pause,
// saying what run returned. One that went on would let the test check an
// overlap that never happened.
func TestHoldInCallbackEnded(t *testing.T) {
	url := postgrestest.Migrated(t)
	test := &failureRecorder{TB: t}

	postgrestest.HoldInCallback(test, connect(t, url), func(func() error) error {
		return errors.New("refused by the test")
	})

	assert.True(t, test.failed, "HoldInCallback passed a run that never paused")
	assert.Contains(t, test.message(), "run ended before its callback, returning refused by the test")
}

// [postgrestest.HoldInCallback] fails when run waits for a lock before it
// calls pause, as [postgrestest.NotBlocked] does: the test's lock, not the
// one run means to hold, would decide the overlap.
func TestHoldInCallbackWaits(t *testing.T) {
	// Given a held row.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	ask := askUserRow(t, connect(t, url), 0)
	test := &failureRecorder{TB: t}

	// When HoldInCallback runs a read of it before the pause.
	finish := postgrestest.HoldInCallback(test, connect(t, url), func(pause func() error) error {
		if err := ask(); err != nil {
			return err
		}
		return pause()
	})

	// Then it fails, saying run waited; once the row is free, run pauses
	// and finish lets it end.
	assert.True(t, test.failed, "HoldInCallback passed a run that waited for a lock")
	assert.Contains(t, test.message(), "a query waited for a lock while op ran")
	assert.Contains(t, test.message(), "run waited for a lock before its callback")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, finish())
}

// [postgrestest.WaitForLockBy] waits only for a session with the name it
// is given: a test running amplop's processes on its database tells a
// request's wait from a background job's.
func TestWaitForLockBy(t *testing.T) {
	// Given a held row that a session named other waits for.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	otherDone := postgrestest.Blocked(t, connect(t, url), askUserRow(t, connect(t, url+"&application_name=other"), 0), "the other session did not wait")
	observer := connect(t, url)

	// When WaitForLockBy watches for a session named mine, before and after
	// one asks for the row; the first watch, expected to fail, has a short
	// time limit, and the second the full one.
	var failedBefore bool
	var messageBefore string
	t.Run("before", func(t *testing.T) {
		postgrestest.SetTimeLimit(t, 300*time.Millisecond)
		test := &failureRecorder{TB: t}
		postgrestest.WaitForLockBy(test, observer, "mine")
		failedBefore, messageBefore = test.failed, test.message()
	})
	mineDone := background(askUserRow(t, connect(t, url+"&application_name=mine"), 0))
	postgrestest.WaitForLockBy(t, observer, "mine", "the session named mine did not wait")

	// Then only the named session's wait counts.
	assert.True(t, failedBefore, "WaitForLockBy counted another session's wait")
	assert.Contains(t, messageBefore, `no query of a session named "mine" waited for a lock in 300ms`)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, <-otherDone)
	require.NoError(t, <-mineDone)
}

// [postgrestest.WaitForLockBy] fails when it cannot read the waiting
// queries, e.g. on a closed connection. One that went on would pass
// without a wait.
func TestWaitForLockByReadFails(t *testing.T) {
	closed := connect(t, postgrestest.Migrated(t))
	require.NoError(t, closed.Close(t.Context()))
	postgrestest.SetTimeLimit(t, 100*time.Millisecond)
	test := &failureRecorder{TB: t}

	postgrestest.WaitForLockBy(test, closed, "mine")

	assert.True(t, test.failed, "WaitForLockBy passed on reads that failed")
}

// [postgrestest.Receive] returns the value a goroutine sends.
func TestReceive(t *testing.T) {
	ch := make(chan int, 1)
	go func() { ch <- 7 }()

	got := postgrestest.Receive(t, ch, "the goroutine sent nothing")

	assert.Equal(t, 7, got)
}

// [postgrestest.Receive] fails as a hang when no value comes within its
// time limit, saying what did not come.
func TestReceiveHangs(t *testing.T) {
	postgrestest.SetTimeLimit(t, 100*time.Millisecond)
	test := &failureRecorder{TB: t}

	got := postgrestest.Receive(test, make(chan int), "the goroutine sent nothing")

	assert.True(t, test.failed, "Receive passed with no value")
	assert.Contains(t, test.message(), "no value came in 100ms")
	assert.Contains(t, test.message(), "the goroutine sent nothing")
	assert.Zero(t, got)
}

// failureRecorder is a test that records a failure instead of ending, so a
// test can check that a helper fails and what it says.
type failureRecorder struct {
	testing.TB
	failed   bool
	messages []string
}

func (r *failureRecorder) Errorf(format string, args ...any) {
	r.failed = true
	r.messages = append(r.messages, fmt.Sprintf(format, args...))
}

func (r *failureRecorder) FailNow() { r.failed = true }

// message returns every failure message recorded, joined.
func (r *failureRecorder) message() string {
	return strings.Join(r.messages, "\n")
}

// holdUserRow saves one user at url and returns a transaction that holds
// its row, rolled back when the test ends if still open.
func holdUserRow(t *testing.T, url string) pgx.Tx {
	t.Helper()
	conn := connect(t, url)
	_, err := conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('alex@example.com', 'hash', 'member', now())")
	require.NoError(t, err)
	holder, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = holder.Exec(t.Context(), "SELECT id FROM users FOR UPDATE")
	require.NoError(t, err)
	return holder
}

// askUserRow returns an operation that asks for the user's row on waiter,
// after a pause in which waiter runs a query that waits for no lock, and
// returns the read's error once the row is free.
func askUserRow(t *testing.T, waiter *pgx.Conn, pause time.Duration) func() error {
	return func() error {
		_, err := waiter.Exec(context.WithoutCancel(t.Context()), fmt.Sprintf("SELECT pg_sleep(%g); SELECT id FROM users FOR UPDATE", pause.Seconds()))
		return err
	}
}

// holdAdvisoryLock returns a transaction at url that holds advisory lock
// key, rolled back when the test ends if still open.
func holdAdvisoryLock(t *testing.T, url string, key int64) pgx.Tx {
	t.Helper()
	holder, err := connect(t, url).Begin(t.Context())
	require.NoError(t, err)
	_, err = holder.Exec(t.Context(), "SELECT pg_advisory_xact_lock($1)", key)
	require.NoError(t, err)
	return holder
}

// askAdvisoryLock returns an operation that asks for advisory lock key on
// waiter and returns once it has it, letting it go at once. The wait ends
// after 20 seconds, so a helper that misses it fails the test with the
// lock's timeout instead of waiting for its own time limit.
func askAdvisoryLock(t *testing.T, waiter *pgx.Conn, key int64) func() error {
	return func() error {
		_, err := waiter.Exec(context.WithoutCancel(t.Context()), fmt.Sprintf("SET lock_timeout = '20s'; SELECT pg_advisory_xact_lock(%d)", key))
		return err
	}
}

// background runs op in a goroutine; the channel gives its error.
func background(op func() error) <-chan error {
	done := make(chan error, 1)
	go func() { done <- op() }()
	return done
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
