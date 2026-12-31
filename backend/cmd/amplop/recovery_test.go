package main

import (
	"context"
	"os"
	"os/exec"
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

func TestRecoveryNoURL(t *testing.T) {
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", "short")
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "invalid")

	err := run(t.Context(), []string{"recover-admin", "admin@example.com"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}

// recover-admin with a missing or extra argument, or an option that is
// misspelled or misplaced, prints the usage text and reads no settings, so it
// changes nothing.
func TestRecoveryUsage(t *testing.T) {
	for name, args := range map[string][]string{
		"no address":               {},
		"extra argument":           {"admin@example.com", "private-argument"},
		"option without address":   {"--remove-system-email"},
		"option after the address": {"admin@example.com", "--remove-system-email"},
		"misspelled option":        {"--remove-systememail", "private-argument"},
		"option as the address":    {"--remove-systememail"},
		"option as the last word":  {"--", "admin@example.com", "--remove-system-email"},
	} {
		t.Run(name, func(t *testing.T) {
			// When
			err := run(t.Context(), append([]string{"recover-admin"}, args...), discard)

			// Then
			require.ErrorIs(t, err, errUsage)
			assert.NotContains(t, err.Error(), "private-argument")
		})
	}
}

// Only the option makes recover-admin remove the system email settings, in each
// form package flag takes, and an address that starts with dashes, given after
// "--", is no option.
func TestRecoveryOption(t *testing.T) {
	for _, c := range []struct {
		name  string
		email string // the administrator's
		args  []string
		saved int // settings rows afterwards
	}{
		{"kept without the option", "admin@example.com", []string{"admin@example.com"}, 1},
		{"removed with the option", "admin@example.com", []string{"--remove-system-email", "admin@example.com"}, 0},
		{"removed with the option twice", "admin@example.com", []string{"--remove-system-email", "--remove-system-email", "admin@example.com"}, 0},
		{"removed with one dash", "admin@example.com", []string{"-remove-system-email", "admin@example.com"}, 0},
		{"kept with the option off", "admin@example.com", []string{"--remove-system-email=false", "admin@example.com"}, 1},
		{"kept for an address with dashes", "--remove-system-email@example.com", []string{"--", "--remove-system-email@example.com"}, 1},
		{"removed for an address with dashes", "--admin@example.com", []string{"--remove-system-email", "--", "--admin@example.com"}, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given an administrator, saved system email settings, and the command
			// as its own process, with the new password piped in.
			dbURL := postgrestest.Migrated(t)
			conn, err := pgx.Connect(t.Context(), dbURL)
			require.NoError(t, err)
			defer conn.Close(context.Background())
			_, err = conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, $2, 'admin', now())",
				c.email, "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ$ZVrRXqxlLcWfcXCnMyv0m4Rpvh/bnCi7")
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), `INSERT INTO system_email (host, port, security, from_address, from_name, saved_at, saved_by_user_id) SELECT 'smtp.example.com', 25, 'none', 'amplop@example.com', 'amplop', now(), id FROM users`)
			require.NoError(t, err)
			command := exec.CommandContext(t.Context(), os.Args[0], append([]string{"recover-admin"}, c.args...)...)
			command.Env = append(os.Environ(), runMainEnv+"=1",
				"AMPLOP_DATABASE_URL="+postgrestest.Address(dbURL), "AMPLOP_DATABASE_PASSWORD="+postgrestest.Password())
			command.Stdin = strings.NewReader("the operator's recovery password\n")

			// When it runs.
			output, err := command.CombinedOutput()

			// Then the administrator is recovered either way.
			require.NoError(t, err, "output: %s", output)
			assert.Contains(t, string(output), "Password replaced.")
			var saved int
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM system_email").Scan(&saved))
			assert.Equal(t, c.saved, saved)
		})
	}
}
