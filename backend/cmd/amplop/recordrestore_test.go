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

// record-restore needs the database's settings alone, and prints its answer
// where docker compose run shows it, with no log line beside it. The next amplop
// migrate then prepares the database.
func TestRecordRestore(t *testing.T) {
	// Given record-restore as its own process on a migrated database, with
	// another setting that would stop a server.
	url := postgrestest.Migrated(t)
	command := exec.CommandContext(t.Context(), os.Args[0], "record-restore")
	command.Env = append(os.Environ(), runMainEnv+"=1",
		"AMPLOP_DATABASE_URL="+postgrestest.Address(url), "AMPLOP_DATABASE_PASSWORD="+postgrestest.Password(),
		"AMPLOP_ENCRYPTION_KEYS=invalid")
	var stdout, stderr strings.Builder
	command.Stdout, command.Stderr = &stdout, &stderr

	// When it runs.
	err := command.Run()

	// Then it succeeds, and only its answer is written.
	require.NoError(t, err, "stderr: %s", stderr.String())
	assert.True(t, strings.HasPrefix(stdout.String(), "Done. amplop now knows that the database "), stdout.String())
	assert.Empty(t, stderr.String())

	// And amplop migrate prepares the database.
	t.Setenv("AMPLOP_DATABASE_URL", postgrestest.Address(url))
	t.Setenv("AMPLOP_DATABASE_PASSWORD", postgrestest.Password())
	require.NoError(t, run(t.Context(), []string{"migrate"}, discard))
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	var waiting, prepared int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM recorded_restore), (SELECT count(*) FROM audit_events WHERE action = 'database-restored')").Scan(&waiting, &prepared))
	assert.Zero(t, waiting)
	assert.Equal(t, 1, prepared)
}

// record-restore names the missing setting instead of guessing a database.
func TestRecordRestoreNoURL(t *testing.T) {
	// Given no database address.
	t.Setenv("AMPLOP_DATABASE_URL", "")

	// When record-restore runs.
	err := run(t.Context(), []string{"record-restore"}, discard)

	// Then its error names the setting.
	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}
