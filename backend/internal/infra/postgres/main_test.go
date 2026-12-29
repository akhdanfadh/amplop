package postgres

import (
	"context"
	"log"
	"log/slog"
	"os"
	"strings"
	"testing"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

// TestMain leaves out the PG* variables of the shell that runs the tests,
// which pgx reads while it parses an address, so a developer's own, e.g.
// PGSSLMODE or PGPASSWORD, changes no result. It then starts PostgreSQL.
func TestMain(m *testing.M) {
	for _, variable := range os.Environ() {
		name, _, _ := strings.Cut(variable, "=")
		if !strings.HasPrefix(name, "PG") {
			continue
		}
		if err := os.Unsetenv(name); err != nil {
			log.Fatal(err)
		}
	}
	postgrestest.Main(m, postgrestest.Options{
		Up: func(ctx context.Context, dbURL string, logger *slog.Logger) error {
			return Migrate(ctx, databaseSettings(dbURL), nil, logger)
		},
		DownTo: func(ctx context.Context, dbURL string, version int64) error {
			return DownTo(ctx, databaseSettings(dbURL), version)
		},
	})
}

// databaseSettings returns the kit's database at dbURL as amplop's
// settings, its password apart from the address.
func databaseSettings(dbURL string) Settings {
	return Settings{URL: postgrestest.Address(dbURL), Password: sensitive.NewText(postgrestest.Password())}
}
