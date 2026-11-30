package dbos

import (
	"log/slog"
	"testing"

	"amplop/internal/postgrestest"
	"amplop/internal/repository/postgres"
)

var discard = slog.New(slog.DiscardHandler)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Migrations{Up: postgres.Migrate})
}
