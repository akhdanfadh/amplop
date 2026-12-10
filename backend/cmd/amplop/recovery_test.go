package main

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRecoveryNoURL(t *testing.T) {
	t.Setenv("AMPLOP_DATABASE_URL", "")
	t.Setenv("AMPLOP_SETUP_TOKEN", "short")
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "invalid")

	err := run(t.Context(), []string{"recover-admin", "admin@example.com"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}

func TestRecoveryUsage(t *testing.T) {
	for _, args := range [][]string{{"recover-admin"}, {"recover-admin", "admin@example.com", "private-argument"}} {
		err := run(t.Context(), args, discard)

		require.ErrorIs(t, err, errUsage)
		assert.NotContains(t, err.Error(), "private-argument")
	}
}
