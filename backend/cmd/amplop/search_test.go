package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// search rebuild names the missing setting instead of guessing a database.
func TestSearchRebuildNoURL(t *testing.T) {
	t.Setenv("AMPLOP_DATABASE_URL", "")

	err := run(context.Background(), []string{"search", "rebuild"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}
