package identitystore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/maintenance"
	"amplop/internal/util/memberid"
)

// An action storage does not know is refused, never taken as an end.
func TestUpdateMaintenanceUnknownAction(t *testing.T) {
	// Given amplop under maintenance.
	db, conn := setupStorage(t)
	_, err := conn.Exec(t.Context(), "UPDATE maintenance SET active = true")
	require.NoError(t, err)

	// When update asks for an action that does not exist.
	err = db.UpdateMaintenance(t.Context(), memberid.ID{}, func(bool) (maintenance.Change, error) {
		return maintenance.Change{Action: "pause", At: fixtureTime}, nil
	})

	// Then
	require.EqualError(t, err, `unknown maintenance action "pause"`)
	active, err := db.ReadMaintenance(t.Context())
	require.NoError(t, err)
	assert.True(t, active)
	var events int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM audit_events").Scan(&events))
	assert.Zero(t, events)
}
