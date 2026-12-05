package postgres

import (
	"testing"

	"amplop/internal/infra/postgres/postgrestest"
)

func TestMain(m *testing.M) {
	postgrestest.Main(m, postgrestest.Options{Up: Migrate, DownTo: DownTo})
}
