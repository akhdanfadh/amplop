package server

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// An operator whose start-maintenance could not print its answer reads why.
// Maintenance has started all the same.
func TestStartMaintenanceOutputFails(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	// When
	err = StartMaintenance(t.Context(), databaseSettings(url), failingWriter{}, microtime.Now)

	// Then
	require.ErrorIs(t, err, errOutput)
	var active bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT active FROM maintenance").Scan(&active))
	assert.True(t, active)
}
