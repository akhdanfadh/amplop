// Package postgrestest gives a package's tests PostgreSQL databases of their
// own: one container per package, started by [Main] from the package's
// TestMain, and a new database for each test, copied from a template:
// the migrated one, or one [NewTemplate] fills. [Blocked] lets a test
// check that an operation waits for another's lock, and [NotBlocked] that
// it does not.
// Docker must be running; without it the tests fail rather than skip.
//
// DESIGN: Before the tests run, [Main] migrates one template database and
// closes it to connections. [Migrated] then copies it, far faster than
// running every migration for each test. PostgreSQL copies a template only
// while no other session is connected to it.
package postgrestest

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"log"
	"log/slog"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"amplop/internal/deployimage"
)

// templateName is the database [Main] migrates and [Migrated] copies.
const templateName = "amplop_template"

// timeLimit is how long [Blocked], [WaitForLockBy], and [NotBlocked] watch
// an operation that neither ends nor waits for a lock, and [Receive]
// waits for a value, before failing the test as a hang. [Main] makes
// PostgreSQL's lock_timeout twice as long.
//
// DESIGN: A query reaches its lock in milliseconds, and an operation that
// ends, or waits, gives its result at once, so the time limit decides no
// result: it only ends a test that would otherwise hang. A minute outlasts
// a slow or briefly stalled PostgreSQL, e.g. under a full test run.
var timeLimit = time.Minute

// lockPoll is how often the helpers count the queries waiting for a lock.
// A query reaches its lock in milliseconds, so a short poll keeps a test
// that waits for one fast, and each count is one small query.
const lockPoll = 10 * time.Millisecond

// Options says how [Main] prepares a package's PostgreSQL.
type Options struct {
	// Up applies every migration to the database at url, logging to
	// logger: repository/postgres's Migrate.
	Up func(ctx context.Context, url string, logger *slog.Logger) error
	// DownTo undoes amplop's own migrations above version at url, for
	// [MigratedTo]; the workflow tables Up adds stay. Nil when no test of
	// the package asks for one.
	DownTo func(ctx context.Context, url string, version int64) error
	// MaxConnections is PostgreSQL's max_connections, for a package whose
	// tests run side by side, each with servers holding pools of their
	// own. Zero keeps PostgreSQL's default of 100.
	MaxConnections int
}

// The package's PostgreSQL, set by [Main].
var (
	// admin is a pool on the container's default database, used to create
	// and drop the tests' databases and to watch them for lock waits.
	admin *pgxpool.Pool
	// adminURL is admin's URL, whose path each test's database replaces.
	adminURL *url.URL
	options  Options
)

// Main starts PostgreSQL in the image deploy/compose.yaml runs, migrates
// the template with [Options.Up], runs the package's tests, and stops
// PostgreSQL. A package's TestMain calls it:
//
//	func TestMain(m *testing.M) {
//		postgrestest.Main(m, postgrestest.Options{Up: postgres.Migrate})
//	}
//
// It stops the test program if PostgreSQL does not start or the template
// cannot be migrated. PostgreSQL ends any lock wait after twice
// timeLimit, as its lock_timeout, with "canceling statement due to lock
// timeout".
//
// DESIGN: lock_timeout only reports a hang that no helper watches, e.g. a
// storage call a test makes directly while it holds the lock the call
// needs: the call fails by name instead of waiting until go test's own
// timeout, which ends every test after it too. No test holds a lock that
// long on purpose. It is twice the helpers' time limit because a wait a
// helper watches may have started before the helper's timer, e.g. a
// [Receive] after [Blocked]: the helper then still reports the hang
// first, and a test that expects the operation to fail cannot take the
// lock timeout's error for the failure it expects. SetTimeLimit does not
// change it: PostgreSQL reads it once, at start.
func Main(m *testing.M, given Options) {
	ctx := context.Background()
	options = given

	image, err := deployimage.Ref("postgres")
	if err != nil {
		log.Fatal(err)
	}
	settings := []testcontainers.ContainerCustomizer{
		tcpostgres.BasicWaitStrategies(),
		testcontainers.WithCmdArgs("-c", fmt.Sprintf("lock_timeout=%d", 2*timeLimit.Milliseconds())),
	}
	if options.MaxConnections > 0 {
		settings = append(settings, testcontainers.WithCmdArgs("-c", fmt.Sprintf("max_connections=%d", options.MaxConnections)))
	}
	container, err := tcpostgres.Run(ctx, image, settings...)
	if err != nil {
		log.Fatalf("start PostgreSQL (is Docker running?): %v", err)
	}
	stop := func() {
		if err := testcontainers.TerminateContainer(container); err != nil {
			log.Printf("stop PostgreSQL: %v", err)
		}
	}

	if err := prepare(ctx, container); err != nil {
		// log.Fatal skips deferred calls.
		stop()
		log.Fatal(err)
	}
	// Deferred calls run in reverse order, so the pool closes before
	// PostgreSQL stops.
	defer stop()
	defer admin.Close()

	m.Run()
}

// prepare connects admin to container and builds the template.
func prepare(ctx context.Context, container *tcpostgres.PostgresContainer) error {
	connString, err := container.ConnectionString(ctx, "sslmode=disable")
	if err != nil {
		return fmt.Errorf("PostgreSQL URL: %w", err)
	}
	adminURL, err = url.Parse(connString)
	if err != nil {
		return err
	}
	admin, err = pgxpool.New(ctx, connString)
	if err != nil {
		return err
	}

	// Create the template and migrate it.
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+templateName); err != nil {
		return err
	}
	if err := options.Up(ctx, databaseURL(templateName), slog.New(slog.DiscardHandler)); err != nil {
		return fmt.Errorf("migrate the template: %w", err)
	}

	// Close it to connections.
	return closeTemplate(ctx, templateName)
}

// closeTemplate closes the database name to connections and ends the
// sessions still on it, so it can be copied. It returns the database's
// error.
func closeTemplate(ctx context.Context, name string) error {
	// 1. Close it to connections, so none can open after step 2: one would
	// make every copy fail.
	_, err := admin.Exec(ctx, "ALTER DATABASE "+name+" WITH ALLOW_CONNECTIONS false")
	if err != nil {
		return err
	}

	// 2. End the sessions its filling left behind. The second argument
	// waits up to 5 seconds for each to end; one that outlives it makes the
	// first copy fail as "being accessed by other users".
	_, err = admin.Exec(ctx, "SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname = $1", name)
	return err
}

// Migrated returns the URL of a new database with every migration applied,
// as amplop migrate leaves it. The database is dropped when the test ends,
// closing connections the test left open.
func Migrated(t testing.TB) string {
	t.Helper()
	return create(t, "TEMPLATE "+templateName)
}

// Empty returns the URL of a new database with no tables, e.g. for a test
// of a migration. It is dropped when the test ends.
func Empty(t testing.TB) string {
	t.Helper()
	return create(t, "")
}

// MigratedTo returns the URL of a new database whose amplop migrations stop
// at version, e.g. to save rows in the shape a later migration changes. It
// is a copy of the template with the later migrations undone, so the
// workflow tables stay. It is dropped when the test ends. It fails the
// test if the package's TestMain gave [Main] no [Options.DownTo].
func MigratedTo(t testing.TB, version int64) string {
	t.Helper()
	require.NotNil(t, options.DownTo, "this package's TestMain gives postgrestest.Main no DownTo")

	dbURL := Migrated(t)
	require.NoError(t, options.DownTo(t.Context(), dbURL, version))
	return dbURL
}

// Template is a database tests copy, made by [NewTemplate] from the
// migrated one and filled by its maker, e.g. with accounts made through
// the API.
type Template struct {
	name string
}

// NewTemplate makes a template: a copy of the migrated database that fill
// fills through its URL, closed to connections once fill returns. It needs
// no test, so a test program can make it once, on first use. It drops the
// database and returns fill's error, or the database's, if either fails.
// A template stays until PostgreSQL stops.
func NewTemplate(ctx context.Context, fill func(url string) error) (Template, error) {
	name := newName()
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+name+" TEMPLATE "+templateName); err != nil {
		return Template{}, err
	}
	err := fill(databaseURL(name))
	if err == nil {
		err = closeTemplate(ctx, name)
	}
	if err != nil {
		// Not ctx, which may be what ended fill.
		_, dropErr := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		return Template{}, errors.Join(err, dropErr)
	}
	return Template{name: name}, nil
}

// Copy returns the URL of a new database copied from tmpl. It is dropped
// when the test ends, closing connections the test left open.
func (tmpl Template) Copy(t testing.TB) string {
	t.Helper()
	return create(t, "TEMPLATE "+tmpl.name)
}

// newName returns a database name no other database has, of lowercase
// letters and digits only, so it needs no quoting.
func newName() string {
	return "test_" + strings.ToLower(rand.Text())
}

// create makes a database for one test with the CREATE DATABASE clauses
// given, e.g. a template, and drops it when the test ends. It returns its
// URL.
func create(t testing.TB, clauses string) string {
	t.Helper()

	name := newName()
	_, err := admin.Exec(t.Context(), "CREATE DATABASE "+name+" "+clauses)
	require.NoError(t, err)

	t.Cleanup(func() {
		// Not t.Context(): it is already cancelled when cleanups run.
		_, err := admin.Exec(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		require.NoError(t, err)
	})
	return databaseURL(name)
}

// databaseURL returns the URL of the database name in the package's
// PostgreSQL.
func databaseURL(name string) string {
	u := *adminURL
	u.Path = "/" + name
	return u.String()
}

// Querier runs a query that returns one row, e.g. a [pgx.Conn] or a
// [pgxpool.Pool].
type Querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// Blocked runs op in a goroutine and returns once more queries in db's
// database wait for a lock than did before op started, e.g. for a row the
// test holds. The channel it returns gives op's error when op ends. It
// fails the test at once if op ends before that, giving op's error, and
// after timeLimit if op does neither, listing what the database's
// sessions do. db is any
// connection to that database; it only names it, and the waits are read on
// another connection. msgAndArgs says what did not wait, as in testify's
// checks.
//
// DESIGN: The wait proves only that the test's transactions overlap; the
// test's own checks say what the overlap must produce. Which statement
// waits is how the code takes its locks, which a rebuild may change while
// the behaviour stays, so any new waiting query of the test's database
// counts. A test controls what runs there: when op is the one query that
// can start to wait, a new waiting query is op's. Queries already waiting
// are counted before op starts, as [NotBlocked] counts them, so an op
// started while an earlier one waits must wait itself; they must stay
// waiting until Blocked returns.
//
// DESIGN: op and the transaction it waits for run on the test's context,
// with no deadline of their own. A slow or briefly stalled PostgreSQL then
// only delays the test: a deadline would end op and roll back the holder,
// and the test would fail as if the code took no lock.
func Blocked(t testing.TB, db Querier, op func() error, msgAndArgs ...any) <-chan error {
	t.Helper()

	done := make(chan error, 1)
	name, err := databaseName(t.Context(), db)
	if err != nil {
		// op does not run; the channel gives the error instead, so a caller
		// that reads it after this failure does not block.
		done <- err
		require.NoError(t, err, msgAndArgs...)
		return done
	}
	before, err := waitingQueries(t.Context(), name, "")
	if err != nil {
		done <- err
		require.NoError(t, err, msgAndArgs...)
		return done
	}
	go func() { done <- op() }()
	waitForLock(t, name, "", before, done, hangMessage, msgAndArgs...)
	return done
}

// WaitForLockBy waits until a query of a session whose application_name is
// application, e.g. "amplop serve" for a request's, waits for a lock in
// db's database. It fails the test after timeLimit if none does, listing
// what the database's sessions do. It is for a waiter the test does not
// run itself, e.g. a job of a worker the test started, whose background
// jobs may wait too: the name tells the waiter from them. A test that runs
// the waiting operation itself uses [Blocked]. db and msgAndArgs are as
// for [Blocked].
func WaitForLockBy(t testing.TB, db Querier, application string, msgAndArgs ...any) {
	t.Helper()

	name, err := databaseName(t.Context(), db)
	if err != nil {
		require.NoError(t, err, msgAndArgs...)
		return
	}
	// No baseline: the waiter may already wait when the test asks.
	waitForLock(t, name, application, 0, nil, fmt.Sprintf("no query of a session named %q waited for a lock", application), msgAndArgs...)
}

// WaitForLock waits until a query in db's database waits for a lock, e.g.
// for a row another transaction of the test holds, and fails the test if
// none does within timeLimit, listing what the database's sessions do. db
// and msgAndArgs are as for [Blocked], which runs the waiting operation
// itself and also fails at once when it ends without waiting.
func WaitForLock(t testing.TB, db Querier, msgAndArgs ...any) {
	t.Helper()

	name, err := databaseName(t.Context(), db)
	if err != nil {
		require.NoError(t, err, msgAndArgs...)
		return
	}
	waitForLock(t, name, "", 0, nil, "no query waited for a lock", msgAndArgs...)
}

// Receive returns the next value on ch, e.g. a result a test's goroutine
// sends. It fails the test as a hang after timeLimit if none comes,
// saying msgAndArgs, as in testify's checks, and then returns the zero
// value.
//
// DESIGN: The time limit only reports a hang, as for [Blocked]: a test
// that waits for its goroutines this way ends by name, e.g. when a
// regression leaves them waiting on something no helper watches, instead
// of waiting until go test's own timeout, which ends every test after it
// too.
func Receive[T any](t testing.TB, ch <-chan T, msgAndArgs ...any) T {
	t.Helper()

	limit := time.NewTimer(timeLimit)
	defer limit.Stop()
	select {
	case value := <-ch:
		return value
	case <-limit.C:
		require.FailNow(t, fmt.Sprintf("no value came in %v", timeLimit), msgAndArgs...)
		var zero T
		return zero
	}
}

// databaseName returns the name of db's database.
func databaseName(ctx context.Context, db Querier) (string, error) {
	var name string
	err := db.QueryRow(ctx, "SELECT current_database()").Scan(&name)
	return name, err
}

// waitForLock polls the database name until more queries of client
// sessions in it than before wait for a lock, and returns once they do. A
// non-empty application counts only sessions of that name. ended gives op's result
// when op ends; it is nil for a waiter the test does not run, as for
// [WaitForLockBy]. waitForLock fails the test if op ends first, putting
// op's result back on ended, or if timeLimit passes first, saying hang and
// listing what the database's sessions do.
func waitForLock(t testing.TB, name, application string, before int, ended chan error, hang string, msgAndArgs ...any) {
	t.Helper()

	outcome, _, err := watchLocks(t, name, application, func(waiting int) bool { return waiting > before }, ended, msgAndArgs...)
	switch outcome {
	case watchEnded:
		require.FailNow(t, fmt.Sprintf("op ended without waiting for a lock; it returned %v", err), msgAndArgs...)
	case watchHung:
		require.FailNow(t, fmt.Sprintf("%s in %v; the database's sessions:\n%s", hang, timeLimit, sessions(t.Context(), name)), msgAndArgs...)
	case watchSeen, watchUnread:
	}
}

// NotBlocked runs op in a goroutine and returns op's error once op ends,
// checking meanwhile that no more queries in db's database wait for a lock
// than did before op started, e.g. while the test holds a lock op must
// not need. It fails the test at once if more do, since op's query or one
// it caused waits, and after timeLimit if op neither ends nor waits; both
// failures list what the database's sessions do. db and msgAndArgs are as
// for [Blocked]. After a failure that does not stop the test, it returns
// an error saying what failed.
//
// DESIGN: Queries already waiting when op starts, e.g. one the test made
// wait with [Blocked], are counted then and allowed. One that stopped
// waiting meanwhile would hide a wait of op's, so they must stay waiting
// until op ends. A wait shorter than the poll, lockPoll, can go unseen; a
// wait for a lock the test holds lasts until the test lets go, so it is
// always seen.
func NotBlocked(t testing.TB, db Querier, op func() error, msgAndArgs ...any) error {
	t.Helper()

	name, err := databaseName(t.Context(), db)
	if err != nil {
		require.NoError(t, err, msgAndArgs...)
		return err
	}
	before, err := waitingQueries(t.Context(), name, "")
	if err != nil {
		require.NoError(t, err, msgAndArgs...)
		return err
	}

	done := make(chan error, 1)
	go func() { done <- op() }()
	outcome, waiting, err := watchLocks(t, name, "", func(waiting int) bool { return waiting > before }, done, msgAndArgs...)
	switch outcome {
	case watchEnded:
		return err
	case watchSeen:
		err = fmt.Errorf("a query waited for a lock while op ran: %d waited when it started, %d then", before, waiting)
	case watchHung:
		err = fmt.Errorf("%s in %v", hangMessage, timeLimit)
	case watchUnread:
		return errors.New("the lock count could not be read")
	}
	require.FailNow(t, fmt.Sprintf("%v; the database's sessions:\n%s", err, sessions(t.Context(), name)), msgAndArgs...)
	return err
}

// hangMessage says that an operation a test runs neither ended nor waited.
const hangMessage = "op neither ended nor waited for a lock"

// watchOutcome is how [watchLocks] ended.
type watchOutcome int

const (
	// watchSeen: the count of queries waiting for a lock was one the caller
	// watched for.
	watchSeen watchOutcome = iota
	// watchEnded: op ended first.
	watchEnded
	// watchHung: timeLimit passed first.
	watchHung
	// watchUnread: the lock count could not be read, and the test has
	// failed.
	watchUnread
)

// watchLocks polls how many queries of client sessions in the database
// name wait for a lock, every lockPoll, and returns watchSeen and the
// count once seen holds for it. A non-empty application counts only
// sessions of that name. ended gives op's result when op ends; it is nil
// for a waiter the test does not run. watchLocks returns watchEnded and
// op's result, which it puts back on ended, if op ends first; watchHung if
// timeLimit passes first; and watchUnread, having failed the test, if the
// count cannot be read.
func watchLocks(t testing.TB, name, application string, seen func(waiting int) bool, ended chan error, msgAndArgs ...any) (watchOutcome, int, error) {
	t.Helper()

	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	limit := time.NewTimer(timeLimit)
	defer limit.Stop()
	waiting := 0
	for {
		// 1. Take op's end before counting again. When op's end and a tick
		// arrive together, the select below picks either, and a count read
		// after op ended could take another session's wait for op's.
		select {
		case err := <-ended:
			ended <- err
			return watchEnded, waiting, err
		default:
		}

		// 2. Count the waiting queries.
		var err error
		waiting, err = waitingQueries(t.Context(), name, application)
		if err != nil {
			require.NoError(t, err, msgAndArgs...)
			return watchUnread, 0, err
		}
		if seen(waiting) {
			return watchSeen, waiting, nil
		}

		select {
		case err := <-ended:
			ended <- err
			return watchEnded, waiting, err
		case <-limit.C:
			return watchHung, waiting, nil
		case <-tick.C:
		}
	}
}

// waitingQueries counts the queries of client sessions in the database
// name, of a session named application or of any if it is empty, that
// wait for a lock.
func waitingQueries(ctx context.Context, name, application string) (int, error) {
	// PostgreSQL reports a wait for a row, a table, or an advisory lock
	// alike as wait_event_type 'Lock'. A session that holds a lock and
	// waits for its client to send more reports 'Client'. Only client
	// sessions count: autovacuum can briefly wait for a lock, e.g. to
	// truncate a table, and its wait would read as the test's, passing
	// [Blocked] before the test's own query waits or failing
	// [NotBlocked]. PostgreSQL's isolation tester likewise counts only
	// waits among the sessions it runs.
	const query = `SELECT count(*) FROM pg_stat_activity
		WHERE datname = $1 AND wait_event_type = 'Lock'
		AND backend_type = 'client backend'
		AND ($2 = '' OR application_name = $2)`
	var waiting int
	err := admin.QueryRow(ctx, query, name, application).Scan(&waiting)
	return waiting, err
}

// sessions lists what each session in the database name does, one line
// each, for a failure message.
func sessions(ctx context.Context, name string) string {
	const query = `SELECT pid, application_name, backend_type, coalesce(state, ''),
		coalesce(wait_event_type || '/' || wait_event, 'none'),
		coalesce(date_trunc('milliseconds', clock_timestamp() - state_change)::text, ''),
		left(coalesce(query, ''), 200)
		FROM pg_stat_activity WHERE datname = $1 ORDER BY pid`
	rows, err := admin.Query(ctx, query, name)
	if err != nil {
		return "unknown: " + err.Error()
	}
	lines, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (string, error) {
		var pid int32
		var application, backend, state, wait, since, text string
		err := row.Scan(&pid, &application, &backend, &state, &wait, &since, &text)
		return fmt.Sprintf("pid %d %q (%s): %s for %s, waiting for %s, query: %s", pid, application, backend, state, since, wait, text), err
	})
	if err != nil {
		return "unknown: " + err.Error()
	}
	if len(lines) == 0 {
		return "none"
	}
	return strings.Join(lines, "\n")
}
