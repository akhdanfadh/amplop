package dbosutil

import (
	"log/slog"
	"testing"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

var discard = slog.New(slog.DiscardHandler)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{Up: postgres.Migrate})
}
