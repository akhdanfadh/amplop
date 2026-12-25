package attemptstore

import (
	"context"
	"log/slog"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"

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

// migratedPool returns a pool on a new database with every migration
// applied, closed when the test ends.
func migratedPool(t *testing.T) *pgxpool.Pool {
	t.Helper()
	pool, err := postgres.Open(t.Context(), databaseSettings(postgrestest.Migrated(t)), "attemptstore test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}
