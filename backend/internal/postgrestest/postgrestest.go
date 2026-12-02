// Package postgrestest gives a package's tests PostgreSQL databases of their
// own: one container per package, started by [Main] from the package's
// TestMain, and a new database for each test, copied from a template:
// the migrated one, or one [NewTemplate] fills. [WaitForLock] lets a test
// check that one query waits for another's lock.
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
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"amplop/internal/deployimage"
)

// templateName is the database [Main] migrates and [Migrated] copies.
const templateName = "amplop_template"

// lockWait bounds [WaitForLock]. A query reaches its lock in milliseconds;
// the bound only decides how long a failing test takes to say so.
var lockWait = 10 * time.Second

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
// cannot be migrated.
func Main(m *testing.M, given Options) {
	ctx := context.Background()
	options = given

	image, err := deployimage.Ref("postgres")
	if err != nil {
		log.Fatal(err)
	}
	settings := []testcontainers.ContainerCustomizer{tcpostgres.BasicWaitStrategies()}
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

// WaitForLock waits until a query in db's database waits for a lock, e.g.
// for a row another transaction of the test holds, and fails the test if
// none does within lockWait. db is any connection to that database; it
// only names it, and the waits are read on another connection. msgAndArgs
// says what did not wait, as in testify's checks.
//
// DESIGN: The wait proves only that the test's transactions overlap; the
// test's own checks say what the overlap must produce. Which statement
// waits is how the code takes its locks, which a rebuild may change while
// the behaviour stays, so any query of the test's database blocked on a
// lock counts. A test controls what runs there: when it starts one query
// that can wait, a waiting query is that one. A test that runs amplop's
// processes on its database, whose background jobs may wait too, names
// the waiter with [WaitForLockBy] instead.
func WaitForLock(t testing.TB, db Querier, msgAndArgs ...any) {
	t.Helper()
	waitForLock(t, db, "", msgAndArgs...)
}

// WaitForLockBy waits as [WaitForLock] does, for a query of a session whose
// application_name is application, e.g. "amplop serve" for a request's.
func WaitForLockBy(t testing.TB, db Querier, application string, msgAndArgs ...any) {
	t.Helper()
	waitForLock(t, db, application, msgAndArgs...)
}

// waitForLock waits until a query in db's database, of a session named
// application or of any session if it is empty, waits for a lock, and
// fails the test if none does within lockWait.
func waitForLock(t testing.TB, db Querier, application string, msgAndArgs ...any) {
	t.Helper()

	// PostgreSQL reports a wait for a row, a table, or an advisory lock
	// alike as wait_event_type 'Lock'. A session that holds a lock and
	// waits for its client to send more reports 'Client'.
	const query = `SELECT EXISTS (
		SELECT 1 FROM pg_stat_activity
		WHERE datname = $1 AND wait_event_type = 'Lock'
		AND ($2 = '' OR application_name = $2)
	)`
	var name string
	require.NoError(t, db.QueryRow(t.Context(), "SELECT current_database()").Scan(&name))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		var waiting bool
		require.NoError(c, admin.QueryRow(t.Context(), query, name, application).Scan(&waiting))
		assert.True(c, waiting, "no query waited for a lock")
	}, lockWait, 10*time.Millisecond, msgAndArgs...)
}
