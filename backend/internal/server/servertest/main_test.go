package servertest

import (
	"context"
	"log/slog"
	"testing"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

// The tests here need PostgreSQL alone, so they start it without [Main]'s
// other systems. A test of the kit through a deployment sits in apitests.
func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return postgres.Migrate(ctx, databaseSettings(dbURL), nil, logger)
		},
	})
}
