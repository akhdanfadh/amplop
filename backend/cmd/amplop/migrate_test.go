package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// migrate names the missing setting instead of guessing a database.
func TestMigrateNoURL(t *testing.T) {
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "invalid")
	t.Setenv("AMPLOP_DATABASE_URL", "")

	err := run(context.Background(), []string{"migrate"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}
