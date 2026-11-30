// Package postgrestest gives a package's tests PostgreSQL databases of their
// own: one container per package, started by [Main] from the package's
// TestMain, and a new database for each test. Only tests import it. Docker
// must be running; without it the tests fail rather than skip.
//
// DESIGN: Before the tests run, [Main] migrates one template database and
// closes it to connections. [Migrated] then copies it, far faster than
// running every migration for each test. PostgreSQL copies a template only
// while no other session is connected to it.
package postgrestest

import (
	"context"
	"crypto/rand"
	"fmt"
	"log"
	"log/slog"
	"net/url"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"github.com/testcontainers/testcontainers-go"
	tcpostgres "github.com/testcontainers/testcontainers-go/modules/postgres"

	"amplop/internal/deployimage"
)

// templateName is the database [Main] migrates and [Migrated] copies.
const templateName = "amplop_template"

// Migrations moves a database between migration versions, for [Main].
type Migrations struct {
	// Up applies every migration to the database at url, logging to
	// logger: repository/postgres's Migrate.
	Up func(ctx context.Context, url string, logger *slog.Logger) error
	// DownTo undoes amplop's own migrations above version at url, for
	// [MigratedTo]; the workflow tables Up adds stay. Nil when no test of
	// the package asks for one.
	DownTo func(ctx context.Context, url string, version int64) error
}

// The package's PostgreSQL, set by [Main].
var (
	// admin is a pool on the container's default database, used only to
	// create and drop the tests' databases.
	admin *pgxpool.Pool
	// adminURL is admin's URL, whose path each test's database replaces.
	adminURL   *url.URL
	migrations Migrations
)

// Main starts PostgreSQL in the image deploy/compose.yaml runs, migrates
// the template with [Migrations.Up], runs the package's tests, and stops
// PostgreSQL. A package's TestMain calls it:
//
//	func TestMain(m *testing.M) {
//		postgrestest.Main(m, postgrestest.Migrations{Up: postgres.Migrate})
//	}
//
// It stops the test program if PostgreSQL does not start or the template
// cannot be migrated.
func Main(m *testing.M, given Migrations) {
	ctx := context.Background()
	migrations = given

	image, err := deployimage.Ref("postgres")
	if err != nil {
		log.Fatal(err)
	}
	container, err := tcpostgres.Run(ctx, image, tcpostgres.BasicWaitStrategies())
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

	// 1. Create the template and migrate it.
	if _, err := admin.Exec(ctx, "CREATE DATABASE "+templateName); err != nil {
		return err
	}
	if err := migrations.Up(ctx, databaseURL(templateName), slog.New(slog.DiscardHandler)); err != nil {
		return fmt.Errorf("migrate the template: %w", err)
	}

	// 2. Close it to connections, so none can open after step 3: one would
	// make every copy fail.
	_, err = admin.Exec(ctx, "ALTER DATABASE "+templateName+" WITH ALLOW_CONNECTIONS false")
	if err != nil {
		return err
	}

	// 3. End the sessions a migration left behind. The second argument waits
	// up to 5 seconds for each to end; one that outlives it makes the first
	// copy fail as "being accessed by other users".
	_, err = admin.Exec(ctx, "SELECT pg_terminate_backend(pid, 5000) FROM pg_stat_activity WHERE datname = $1", templateName)
	return err
}

// Migrated returns the URL of a new database with every migration applied,
// as amplop migrate leaves it. The database is dropped when the test ends,
// closing connections the test left open.
func Migrated(t *testing.T) string {
	t.Helper()
	return create(t, "TEMPLATE "+templateName)
}

// Empty returns the URL of a new database with no tables, e.g. for a test
// of a migration. It is dropped when the test ends.
func Empty(t *testing.T) string {
	t.Helper()
	return create(t, "")
}

// MigratedTo returns the URL of a new database whose amplop migrations stop
// at version, e.g. to save rows in the shape a later migration changes. It
// is a copy of the template with the later migrations undone, so the
// workflow tables stay. It is dropped when the test ends. It fails the
// test if the package's TestMain gave [Main] no [Migrations.DownTo].
func MigratedTo(t *testing.T, version int64) string {
	t.Helper()
	require.NotNil(t, migrations.DownTo, "this package's TestMain gives postgrestest.Main no DownTo")

	dbURL := Migrated(t)
	require.NoError(t, migrations.DownTo(t.Context(), dbURL, version))
	return dbURL
}

// create makes a database for one test with the CREATE DATABASE options
// given and drops it when the test ends. It returns its URL.
func create(t *testing.T, options string) string {
	t.Helper()

	// Lowercase letters and digits only, so the name needs no quoting.
	name := "test_" + strings.ToLower(rand.Text())
	_, err := admin.Exec(t.Context(), "CREATE DATABASE "+name+" "+options)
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
