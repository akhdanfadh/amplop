package dbosutil

import (
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// A client needs the workflow tables amplop migrate creates.
func TestClientUnmigrated(t *testing.T) {
	_, err := NewClient(t.Context(), postgrestest.Empty(t), discard)

	require.ErrorContains(t, err, "is at schema version 0")
}
