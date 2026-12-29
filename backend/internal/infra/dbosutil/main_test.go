package dbosutil

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

var discard = slog.New(slog.DiscardHandler)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), nil, logger)
		},
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) postgres.Settings {
	return postgres.Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}

// withoutWorkflowTables returns the URL of a new migrated database that lacks
// the workflow tables.
func withoutWorkflowTables(t *testing.T) string {
	t.Helper()
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(context.Background())
	_, err = conn.Exec(t.Context(), "DROP SCHEMA dbos CASCADE")
	require.NoError(t, err)
	return url
}

// requireNoSessions waits until no session named name is left in the database
// at url: PostgreSQL ends one a moment after its connection closes.
func requireNoSessions(t *testing.T, url, name string) {
	t.Helper()
	// Not one connection: when the wait gives up, its last look may still run,
	// and only a pool's Close waits for it.
	db, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	defer db.Close()
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		var sessions int
		require.NoError(collect, db.QueryRow(t.Context(), "SELECT count(*) FROM pg_stat_activity WHERE datname = current_database() AND application_name = $1", name).Scan(&sessions))
		assert.Zero(collect, sessions)
	}, time.Minute, 5*time.Millisecond, "a session is left")
}
