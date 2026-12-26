package main

import (
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// clear-limits needs the database's settings alone, and prints its answer
// where docker compose exec shows it, with no log line beside it.
func TestClearLimits(t *testing.T) {
	// Given clear-limits as its own process on a migrated database, with
	// another setting that would stop a server.
	command := exec.CommandContext(t.Context(), os.Args[0], "clear-limits")
	command.Env = append(os.Environ(), runMainEnv+"=1",
		"AMPLOP_DATABASE_URL="+postgrestest.Address(postgrestest.Migrated(t)), "AMPLOP_DATABASE_PASSWORD="+postgrestest.Password(),
		"AMPLOP_ENCRYPTION_KEYS=invalid")
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr

	// When it runs.
	err := command.Run()

	// Then it succeeds, and only its answer is written.
	require.NoError(t, err, "stderr: %s", stderr.String())
	assert.True(t, strings.HasPrefix(stdout.String(), "Cleared what these limits had counted:\n"), stdout.String())
	assert.Empty(t, stderr.String())
}

// clear-limits names the missing setting instead of guessing a database.
func TestClearLimitsNoURL(t *testing.T) {
	// Given no database address.
	t.Setenv("AMPLOP_DATABASE_URL", "")

	// When clear-limits runs.
	err := run(t.Context(), []string{"clear-limits"}, discard)

	// Then its error names the setting.
	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}
