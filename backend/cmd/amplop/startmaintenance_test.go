package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// start-maintenance needs the database's settings alone, and prints its answer
// where docker compose exec shows it, with no log line beside it.
func TestStartMaintenance(t *testing.T) {
	// Given a database, and start-maintenance as its own process, with another
	// setting that would stop a server.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	command := exec.CommandContext(t.Context(), os.Args[0], "start-maintenance")
	command.Env = append(os.Environ(), runMainEnv+"=1",
		"AMPLOP_DATABASE_URL="+postgrestest.Address(url), "AMPLOP_DATABASE_PASSWORD="+postgrestest.Password(),
		"AMPLOP_ENCRYPTION_KEYS=invalid")
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr

	// When it runs.
	err = command.Run()

	// Then maintenance has started, and only the answer is written.
	require.NoError(t, err, "stderr: %s", stderr.String())
	assert.True(t, strings.HasPrefix(stdout.String(), "Done. amplop is under maintenance"), stdout.String())
	assert.Empty(t, stderr.String())
	var active bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT active FROM maintenance").Scan(&active))
	assert.True(t, active)
}

// start-maintenance names the missing setting instead of guessing a database.
func TestStartMaintenanceNoURL(t *testing.T) {
	// Given no database address.
	t.Setenv("AMPLOP_DATABASE_URL", "")

	// When start-maintenance runs.
	err := run(t.Context(), []string{"start-maintenance"}, discard)

	// Then its error names the setting.
	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}
