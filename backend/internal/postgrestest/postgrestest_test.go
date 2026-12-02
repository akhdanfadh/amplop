package postgrestest_test

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/pressly/goose/v3"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/postgrestest"
	"amplop/internal/repository/postgres"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{Up: postgres.Migrate, DownTo: downTo, MaxConnections: maxConnections})
}

// maxConnections is a value other than PostgreSQL's default of 100, so
// [TestMainMaxConnections] sees it applied.
const maxConnections = 150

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
		_, err = conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role) VALUES ('alex@example.com', 'hash', 'member')")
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

// [postgrestest.WaitForLock] returns only once another connection waits.
// One that returned early would let every locking test release its lock
// before the other query reached it, and pass without testing anything.
func TestWaitForLock(t *testing.T) {
	// Given a transaction holding the one user's row.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	waiter, observer := connect(t, url), connect(t, url)
	holderPID, waiterPID := holder.Conn().PgConn().PID(), waiter.PgConn().PID()

	// When another connection asks for the row, after a pause that gives
	// a WaitForLock that returns early the time to return.
	done := askUserRow(t, waiter, 300*time.Millisecond)
	postgrestest.WaitForLock(t, observer, "the second read did not wait")

	// Then the read waits for the holder when WaitForLock returns, and goes
	// on once the row is free.
	var blocked bool
	err := observer.QueryRow(t.Context(), "SELECT $1::int = ANY (pg_blocking_pids($2))", holderPID, waiterPID).Scan(&blocked)
	require.NoError(t, err)
	assert.True(t, blocked, "WaitForLock returned before the read waited")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, <-done)
}

// [postgrestest.WaitForLock] fails when no query of its database waits: a
// transaction that holds a row is not waiting, nor is a read waiting in
// another database. One that let the test go on would let a locking test
// pass without its transactions overlapping.
func TestWaitForLockFails(t *testing.T) {
	// Given a held row that nothing asks for, and a read waiting for a row
	// held in another database.
	url := postgrestest.Migrated(t)
	holdUserRow(t, url)
	other := postgrestest.Migrated(t)
	otherHolder := holdUserRow(t, other)
	otherDone := askUserRow(t, connect(t, other), 0)
	postgrestest.WaitForLock(t, connect(t, other), "the other database's read did not wait")
	observer := connect(t, url)
	postgrestest.SetLockWait(t, 300*time.Millisecond)
	test := &failureRecorder{TB: t}

	// When WaitForLock watches the first database.
	postgrestest.WaitForLock(test, observer)

	// Then it fails the test.
	assert.True(t, test.failed, "WaitForLock passed with no query waiting in its database")
	require.NoError(t, otherHolder.Commit(t.Context()))
	require.NoError(t, <-otherDone)
}

// [postgrestest.WaitForLockBy] waits only for a session with the name it
// is given: a test running amplop's processes on its database tells a
// request's wait from a background job's.
func TestWaitForLockBy(t *testing.T) {
	// Given a held row that a session named other waits for.
	url := postgrestest.Migrated(t)
	holder := holdUserRow(t, url)
	otherDone := askUserRow(t, connect(t, url+"&application_name=other"), 0)
	postgrestest.WaitForLock(t, connect(t, url), "the other session did not wait")
	observer := connect(t, url)
	postgrestest.SetLockWait(t, 300*time.Millisecond)
	test := &failureRecorder{TB: t}

	// When WaitForLockBy watches for a session named mine, before and after
	// one asks for the row.
	postgrestest.WaitForLockBy(test, observer, "mine")
	failedBefore := test.failed
	mineDone := askUserRow(t, connect(t, url+"&application_name=mine"), 0)
	postgrestest.WaitForLockBy(t, observer, "mine", "the session named mine did not wait")

	// Then only the named session's wait counts.
	assert.True(t, failedBefore, "WaitForLockBy counted another session's wait")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, <-otherDone)
	require.NoError(t, <-mineDone)
}

// [postgrestest.WaitForLock] fails when its check cannot run, e.g. on a
// closed connection. One that went on would pass without a wait.
func TestWaitForLockCheckFails(t *testing.T) {
	closed := connect(t, postgrestest.Migrated(t))
	require.NoError(t, closed.Close(t.Context()))
	postgrestest.SetLockWait(t, 100*time.Millisecond)
	test := &failureRecorder{TB: t}

	postgrestest.WaitForLock(test, closed)

	assert.True(t, test.failed, "WaitForLock passed on checks that failed")
}

// failureRecorder is a test that records a failure instead of ending, so a
// test can check that a helper fails.
type failureRecorder struct {
	testing.TB
	failed bool
}

func (r *failureRecorder) Errorf(string, ...any) { r.failed = true }

func (r *failureRecorder) FailNow() { r.failed = true }

// holdUserRow saves one user at url and returns a transaction that holds
// its row, rolled back when the test ends if still open.
func holdUserRow(t *testing.T, url string) pgx.Tx {
	t.Helper()
	conn := connect(t, url)
	_, err := conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role) VALUES ('alex@example.com', 'hash', 'member')")
	require.NoError(t, err)
	holder, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = holder.Exec(t.Context(), "SELECT id FROM users FOR UPDATE")
	require.NoError(t, err)
	return holder
}

// askUserRow asks for the user's row on waiter in the background, after
// a pause in which waiter runs a query that waits for no lock. The channel
// gets the read's error once the row is free.
func askUserRow(t *testing.T, waiter *pgx.Conn, pause time.Duration) <-chan error {
	done := make(chan error, 1)
	go func() {
		_, err := waiter.Exec(context.WithoutCancel(t.Context()), fmt.Sprintf("SELECT pg_sleep(%g); SELECT id FROM users FOR UPDATE", pause.Seconds()))
		done <- err
	}()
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
