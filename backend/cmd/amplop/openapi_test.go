package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server"
)

func TestOpenAPI(t *testing.T) {
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "invalid")
	t.Setenv("AMPLOP_TRUSTED_PROXIES", "invalid")
	path := filepath.Join(t.TempDir(), "openapi.json")
	require.NoError(t, run(context.Background(), []string{"export-openapi", path}, discard))

	got, err := os.ReadFile(path)
	require.NoError(t, err)

	want, err := server.Contract(discard)
	require.NoError(t, err)

	// Strings, not bytes: a mismatch then prints as a text diff.
	assert.Equal(t, string(want), string(got))
}
