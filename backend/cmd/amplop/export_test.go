package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
)

func TestExport(t *testing.T) {
	t.Setenv("AMPLOP_ENCRYPTION_KEYS", "invalid")
	t.Setenv("AMPLOP_TRUSTED_PROXIES", "invalid")
	path := filepath.Join(t.TempDir(), "openapi.json")
	require.NoError(t, run(context.Background(), []string{"export", path}, discard))

	got, err := os.ReadFile(path)
	require.NoError(t, err)

	want, err := httpapi.New(discard, httpapi.Services{}).OpenAPI()
	require.NoError(t, err)

	// Strings, not bytes: a mismatch then prints as a text diff.
	assert.Equal(t, string(want), string(got))
}
