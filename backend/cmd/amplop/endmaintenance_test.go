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

// end-maintenance needs the database's settings alone, and prints its answer
// where docker compose exec shows it, with no log line beside it.
func TestEndMaintenance(t *testing.T) {
	// Given a database under maintenance, and end-maintenance as its own
	// process, with another setting that would stop a server.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	_, err = conn.Exec(t.Context(), "UPDATE maintenance SET active = true, reason = 'by-hand'")
	require.NoError(t, err)
	command := exec.CommandContext(t.Context(), os.Args[0], "end-maintenance")
	command.Env = append(os.Environ(), runMainEnv+"=1",
		"AMPLOP_DATABASE_URL="+postgrestest.Address(url), "AMPLOP_DATABASE_PASSWORD="+postgrestest.Password(),
		"AMPLOP_ENCRYPTION_KEYS=invalid")
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr

	// When it runs.
	err = command.Run()

	// Then maintenance has ended, and only the answer is written.
	require.NoError(t, err, "stderr: %s", stderr.String())
	assert.True(t, strings.HasPrefix(stdout.String(), "Done. Maintenance has ended"), stdout.String())
	assert.Empty(t, stderr.String())
	var active bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT active FROM maintenance").Scan(&active))
	assert.False(t, active)
}

// end-maintenance names the missing setting instead of guessing a database.
func TestEndMaintenanceNoURL(t *testing.T) {
	// Given no database address.
	t.Setenv("AMPLOP_DATABASE_URL", "")

	// When end-maintenance runs.
	err := run(t.Context(), []string{"end-maintenance"}, discard)

	// Then its error names the setting.
	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}
