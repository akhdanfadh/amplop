// Package postgrestest gives a package's tests PostgreSQL databases of their
// own: one container per package, started by [Main] from the package's
// TestMain, and a new database for each test, copied from a template:
// the migrated one, or one [NewTemplate] fills. PostgreSQL runs in the
// image, and with the locale and encoding, that deploy/compose.yaml gives
// it. [Blocked] lets a test check that an operation waits for another's
// lock, and [NotBlocked] that it does not; [HoldInCallback] holds a lock
// open in a storage callback while the test runs the other.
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
	"io"
	"log"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcexec "github.com/testcontainers/testcontainers-go/exec"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"amplop/internal/testkit/deployimage"
)

// initdbArgs is the PostgreSQL image's variable for the options its first
// start makes the databases with, among them the locale
// (https://github.com/docker-library/docs/blob/master/postgres/content.md).
// Without it the template gets the image's own locale, and [Main] ends the
// test program with the migration's refusal of it.
const initdbArgs = "POSTGRES_INITDB_ARGS"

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

// lockPoll is how often the helpers read the sessions waiting for a lock.
// A query reaches its lock in milliseconds, so a short poll keeps a test
// that waits for one fast, and each read is one small query.
const lockPoll = 10 * time.Millisecond

// Options says how [Main] prepares a package's PostgreSQL.
type Options struct {
	// Up applies every migration to the database at url, logging to
	// logger: the database kit's Migrate, given [Address] and [Password]
	// apart.
	Up func(ctx context.Context, url string, logger *slog.Logger) error
	// DownTo undoes amplop's own migrations above version at url, for
	// [MigratedTo], and leaves the workflow tables Up adds:
	// the database kit's DownTo. Nil when no test of the package asks
	// for one.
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
	// password is the PostgreSQL superuser's, which [Password] returns.
	password string
	// server is the container PostgreSQL runs in.
	server *tcpostgres.PostgresContainer
)

// Main starts PostgreSQL in the image deploy/compose.yaml runs, migrates
// the template with [Options.Up], runs the package's tests, and stops
// PostgreSQL. A package's TestMain calls it:
//
//	func TestMain(m *testing.M) {
//		postgrestest.Main(m, postgrestest.Options{
//			Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
//				settings := postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
//				return postgres.Migrate(ctx, settings, nil, logger)
//			},
//		})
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
	// Random, so it is text no address, name, or log line holds unless the
	// password itself leaked there.
	password = rand.Text()

	image, imageErr := deployimage.Ref("postgres")
	environment, environmentErr := deployimage.Environment("postgres")
	if err := errors.Join(imageErr, environmentErr); err != nil {
		log.Fatal(err)
	}
	settings := []testcontainers.ContainerCustomizer{
		// Only this one: the others hold ${...} texts Compose fills in.
		testcontainers.WithEnv(map[string]string{initdbArgs: environment[initdbArgs]}),
		tcpostgres.BasicWaitStrategies(),
		tcpostgres.WithPassword(password),
		testcontainers.WithCmdArgs("-c", fmt.Sprintf("lock_timeout=%d", 2*timeLimit.Milliseconds())),
	}
	if options.MaxConnections > 0 {
		settings = append(settings, testcontainers.WithCmdArgs("-c", fmt.Sprintf("max_connections=%d", options.MaxConnections)))
	}
	container, err := tcpostgres.Run(ctx, image, settings...)
	if err != nil {
		log.Fatalf("start PostgreSQL (is Docker running?): %v", err)
	}
	server = container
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

// Password returns the password every URL of the package's PostgreSQL
// holds, which [Main] picks at random. The kit never sets PGPASSWORD, so
// code given only [Address] cannot sign in.
func Password() string {
	return password
}

// Address returns dbURL, a URL of the package's PostgreSQL, without its
// password, as amplop's settings take it. It panics if dbURL is not a
// URL.
func Address(dbURL string) string {
	u, err := url.Parse(dbURL)
	if err != nil {
		panic(err)
	}
	u.User = url.User(u.User.Username())
	return u.String()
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

// Backup dumps the database at dbURL with pg_dump and returns the function that
// loads the dump over the same database with pg_restore, as deploy/README.md,
// "Backups", does, so what was saved in between is gone. Either fails the test
// with the tool's output. Every copy of amplop must have stopped before the
// load, which waits for any session that uses a table.
//
// Unlike the guide's, the dump holds the schema transient: a database host's
// own backup does too, and an update after a restore must cope with it.
func Backup(t testing.TB, dbURL string) (restore func(t testing.TB)) {
	t.Helper()
	u, err := url.Parse(dbURL)
	require.NoError(t, err)
	name := strings.TrimPrefix(u.Path, "/")
	file := "/tmp/" + newName() + ".dump"
	runTool(t, "pg_dump", "-U", u.User.Username(), "--format=custom", "--file="+file, name)
	return func(t testing.TB) {
		t.Helper()
		runTool(t, "pg_restore", "-U", u.User.Username(), "-d", name, "--clean", "--if-exists", "--no-owner", "--single-transaction", file)
	}
}

// runTool runs one of PostgreSQL's own tools beside the server, and fails the
// test with its output if it does.
func runTool(t testing.TB, command ...string) {
	t.Helper()
	code, output, err := server.Exec(t.Context(), command, tcexec.Multiplexed())
	require.NoError(t, err)
	said, err := io.ReadAll(output)
	require.NoError(t, err)
	require.Zero(t, code, "%s: %s", command[0], said)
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

// Blocked runs op in a goroutine and returns once a session in db's
// database that was not waiting for a lock when op started waits for one,
// e.g. for a row the test holds. The channel it returns gives op's error
// when op ends. op runs on a goroutine of its own, so it returns its error
// and never fails the test. Blocked fails the test at once if op ends
// before that, giving op's error, and after timeLimit if op does neither,
// listing what the database's sessions do. db is any connection to that
// database; it only names it, and the waits are read on another
// connection. msgAndArgs says what did not wait, as in testify's checks.
//
// DESIGN: The wait proves only that the test's transactions overlap; the
// test's own checks say what the overlap must produce. Which statement
// waits is how the code takes its locks, which a rebuild may change while
// the behaviour stays, so any new waiting query of the test's database
// counts. A test controls what runs there: when op is the one query that
// can start to wait, a new waiting query is op's. The sessions already
// waiting are read before op starts, as [NotBlocked] reads them, so an op
// started while an earlier query waits must wait itself, whether the
// earlier one goes on waiting or not.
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
	before, err := waitingSessions(t.Context(), name, "")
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
// application, e.g. "amplop api" for a request's, waits for a lock in
// db's database. It fails the test after timeLimit if none does, listing
// what the database's sessions do. It is for a waiter the test does not
// run itself, e.g. a job of a worker the test started, whose background
// jobs may wait too: the name tells the waiter from them. It cannot tell
// apart sessions that share a name, e.g. those of two API copies in one
// test, which all connect as "amplop api". A test that runs the
// waiting operation itself uses [Blocked]. db and msgAndArgs are as for
// [Blocked].
func WaitForLockBy(t testing.TB, db Querier, application string, msgAndArgs ...any) {
	t.Helper()

	name, err := databaseName(t.Context(), db)
	if err != nil {
		require.NoError(t, err, msgAndArgs...)
		return
	}
	// No baseline: the waiter may already wait when the test asks.
	waitForLock(t, name, application, nil, nil, fmt.Sprintf("no query of a session named %q waited for a lock", application), msgAndArgs...)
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

// waitForLock polls the database name until a client session in it that
// is not one of before waits for a lock, and returns once one does. A
// non-empty application counts only sessions of that name. ended gives op's result
// when op ends; it is nil for a waiter the test does not run, as for
// [WaitForLockBy]. waitForLock fails the test if op ends first, putting
// op's result back on ended, or if timeLimit passes first, saying hang and
// listing what the database's sessions do.
func waitForLock(t testing.TB, name, application string, before []int32, ended chan error, hang string, msgAndArgs ...any) {
	t.Helper()

	outcome, _, err := watchLocks(t, name, application, before, ended, msgAndArgs...)
	switch outcome {
	case watchEnded:
		require.FailNow(t, fmt.Sprintf("op ended without waiting for a lock; it returned %v", err), msgAndArgs...)
	case watchHung:
		require.FailNow(t, fmt.Sprintf("%s in %v; the database's sessions:\n%s", hang, timeLimit, sessions(t.Context(), name)), msgAndArgs...)
	case watchSeen, watchUnread:
	}
}

// NotBlocked runs op in a goroutine and returns op's error once op ends,
// checking meanwhile that no session in db's database that was not
// waiting for a lock when op started waits for one, e.g. while the test
// holds a lock op must not need. It fails the test at once if one does,
// since op's query or one it caused waits, and after timeLimit if op
// neither ends nor waits; both failures list what the database's sessions
// do. db and msgAndArgs are as
// for [Blocked]. After a failure that does not stop the test, it returns
// an error saying what failed.
//
// DESIGN: The sessions already waiting when op starts, e.g. one the test
// made wait with [Blocked], are read then and allowed to wait while op
// runs, also again after their first wait ends: op must not take one of
// their connections, e.g. from a pool, once its query is done. A wait
// shorter than the poll, lockPoll, can go unseen; a wait for a lock the
// test holds lasts until the test lets go, so it is always seen.
func NotBlocked(t testing.TB, db Querier, op func() error, msgAndArgs ...any) error {
	t.Helper()

	name, err := databaseName(t.Context(), db)
	if err != nil {
		require.NoError(t, err, msgAndArgs...)
		return err
	}
	before, err := waitingSessions(t.Context(), name, "")
	if err != nil {
		require.NoError(t, err, msgAndArgs...)
		return err
	}

	done := make(chan error, 1)
	go func() { done <- op() }()
	outcome, waiter, err := watchLocks(t, name, "", before, done, msgAndArgs...)
	switch outcome {
	case watchEnded:
		return err
	case watchSeen:
		err = fmt.Errorf("a query waited for a lock while op ran: session %d waits, and was not waiting when op started", waiter)
	case watchHung:
		err = fmt.Errorf("%s in %v", hangMessage, timeLimit)
	case watchUnread:
		return errors.New("the waiting sessions could not be read")
	}
	require.FailNow(t, fmt.Sprintf("%v; the database's sessions:\n%s", err, sessions(t.Context(), name)), msgAndArgs...)
	return err
}

// HoldInCallback runs run in a goroutine and waits until run calls the
// pause function it is given, from a callback that holds a lock, e.g. a
// storage method's. db is any connection to run's database. pause returns
// nil once finish is called, or the test context's error once the test
// ends. finish returns run's error, the same on every call. It fails the
// test if run ends without calling pause, or waits for a lock before it,
// as [NotBlocked] does.
func HoldInCallback(t testing.TB, db Querier, run func(pause func() error) error) (finish func() error) {
	t.Helper()

	ready, release, done := make(chan struct{}), make(chan struct{}), make(chan error, 1)
	err := NotBlocked(t, db, func() error {
		go func() {
			done <- run(func() error {
				close(ready)
				select {
				case <-release:
					return nil
				// Or the test's end: a callback still paused holds its
				// connection, and closing the pool would wait for it forever.
				case <-t.Context().Done():
					return t.Context().Err()
				}
			})
		}()
		select {
		case <-ready:
			return nil
		case err := <-done:
			return fmt.Errorf("run ended before its callback, returning %v", err)
		}
	}, "run waited for a lock before its callback")
	require.NoError(t, err)
	return sync.OnceValue(func() error {
		close(release)
		return <-done
	})
}

// hangMessage says that an operation a test runs neither ended nor waited.
const hangMessage = "op neither ended nor waited for a lock"

// watchOutcome is how [watchLocks] ended.
type watchOutcome int

const (
	// watchSeen: a session the caller did not list waited for a lock.
	watchSeen watchOutcome = iota
	// watchEnded: op ended first.
	watchEnded
	// watchHung: timeLimit passed first.
	watchHung
	// watchUnread: the waiting sessions could not be read, and the test
	// has failed.
	watchUnread
)

// watchLocks reads which client sessions in the database name wait for a
// lock, every lockPoll, and returns watchSeen and the process ID of one
// once a session not in before waits. A non-empty application counts
// only sessions of that name. ended gives op's result when op ends; it is
// nil for a waiter the test does not run. watchLocks returns watchEnded
// and op's result, which it puts back on ended, if op ends first;
// watchHung if timeLimit passes first; and watchUnread, having failed the
// test, if the sessions cannot be read.
func watchLocks(t testing.TB, name, application string, before []int32, ended chan error, msgAndArgs ...any) (watchOutcome, int32, error) {
	t.Helper()

	tick := time.NewTicker(lockPoll)
	defer tick.Stop()
	limit := time.NewTimer(timeLimit)
	defer limit.Stop()
	for {
		// 1. Take op's end before reading again. When op's end and a tick
		// arrive together, the select below picks either, and a read after
		// op ended could take another session's wait for op's.
		select {
		case err := <-ended:
			ended <- err
			return watchEnded, 0, err
		default:
		}

		// 2. Read the waiting sessions.
		waiting, err := waitingSessions(t.Context(), name, application)
		if err != nil {
			require.NoError(t, err, msgAndArgs...)
			return watchUnread, 0, err
		}
		for _, pid := range waiting {
			if !slices.Contains(before, pid) {
				return watchSeen, pid, nil
			}
		}

		select {
		case err := <-ended:
			ended <- err
			return watchEnded, 0, err
		case <-limit.C:
			return watchHung, 0, nil
		case <-tick.C:
		}
	}
}

// waitingSessions returns the process IDs of the client sessions in the
// database name, of a session named application or of any if it is
// empty, whose query waits for a lock.
func waitingSessions(ctx context.Context, name, application string) ([]int32, error) {
	// PostgreSQL reports a wait for a row, a table, or an advisory lock
	// alike as wait_event_type 'Lock'. A session that holds a lock and
	// waits for its client to send more reports 'Client'. Only client
	// sessions count: autovacuum can briefly wait for a lock, e.g. to
	// truncate a table, and its wait would read as the test's, passing
	// [Blocked] before the test's own query waits or failing
	// [NotBlocked]. PostgreSQL's isolation tester likewise counts only
	// waits among the sessions it runs.
	const query = `SELECT pid FROM pg_stat_activity
		WHERE datname = $1 AND wait_event_type = 'Lock'
		AND backend_type = 'client backend'
		AND ($2 = '' OR application_name = $2)`
	rows, err := admin.Query(ctx, query, name, application)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowTo[int32])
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
