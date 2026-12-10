package identitystore

import (
	"context"
	"log/slog"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), logger)
		},
		DownTo: func(ctx context.Context, dbURL string, version int64) error {
			return postgres.DownTo(ctx, databaseSettings(dbURL), version)
		},
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// hashPassword returns password's Argon2id hash, failing the test on an
// error.
func hashPassword(t *testing.T, password string) string {
	t.Helper()
	hash, err := passwordhash.New(t.Context(), sensitive.NewText(password))
	require.NoError(t, err)
	return hash.Reveal()
}

// waitFor waits for group, failing the test as a hang, saying msgAndArgs,
// as [postgrestest.Receive] does.
func waitFor(t *testing.T, group *sync.WaitGroup, msgAndArgs ...any) {
	t.Helper()

	waited := make(chan struct{})
	go func() {
		group.Wait()
		close(waited)
	}()
	postgrestest.Receive(t, waited, msgAndArgs...)
}

// checkViolation is PostgreSQL's error code for a failed CHECK.
const checkViolation = "23514"

var discard = slog.New(slog.DiscardHandler)

// fixtureTime fills a time the service sets from its clock, e.g. when an
// administrator was created. The pool refuses Go's zero time.
var fixtureTime = time.Date(2026, time.December, 9, 12, 0, 0, 0, time.UTC)

// migratedConn returns a connection to a new database with every migration
// applied, closed when the test ends.
func migratedConn(t *testing.T) *pgx.Conn {
	t.Helper()

	conn, err := pgx.Connect(t.Context(), postgrestest.Migrated(t))
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// auditTimes lists when each audit event with action happened, oldest
// first, in UTC.
func auditTimes(t *testing.T, conn *pgx.Conn, action string) []time.Time {
	t.Helper()

	rows, err := conn.Query(t.Context(), "SELECT occurred_at FROM audit_events WHERE action = $1 ORDER BY id", action)
	require.NoError(t, err)
	times, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (time.Time, error) {
		var at time.Time
		err := row.Scan(&at)
		return at.UTC(), err
	})
	require.NoError(t, err)
	return times
}
