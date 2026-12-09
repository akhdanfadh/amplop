package main

import (
	"context"
	"testing"

	"github.com/stretchr/testify/require"
)

// rebuild-search names the missing setting instead of guessing a database.
func TestSearchNoURL(t *testing.T) {
	t.Setenv("AMPLOP_DATABASE_URL", "")

	err := run(context.Background(), []string{"rebuild-search"}, discard)

	require.ErrorContains(t, err, "AMPLOP_DATABASE_URL")
}
