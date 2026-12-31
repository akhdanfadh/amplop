package server

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

// An operator whose end-maintenance could not print its answer reads why.
// Maintenance has ended all the same.
func TestEndMaintenanceOutputFails(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	_, err = conn.Exec(t.Context(), "UPDATE maintenance SET active = true, reason = 'by-hand'")
	require.NoError(t, err)

	// When
	err = EndMaintenance(t.Context(), databaseSettings(url), failingWriter{}, microtime.Now)

	// Then
	require.ErrorIs(t, err, errOutput)
	var active bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT active FROM maintenance").Scan(&active))
	assert.False(t, active)
}
