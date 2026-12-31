package identitystore

import (
	"testing"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/maintenance"
	"amplop/internal/util/memberid"
)

// An action storage does not know is refused, never taken as an end.
func TestUpdateMaintenanceUnknownAction(t *testing.T) {
	// Given amplop under maintenance.
	db, conn := setupStorage(t)
	_, err := conn.Exec(t.Context(), "UPDATE maintenance SET active = true, reason = 'by-hand'")
	require.NoError(t, err)

	// When update asks for an action that does not exist.
	err = db.UpdateMaintenance(t.Context(), memberid.ID{}, func(maintenance.Details) (maintenance.Change, error) {
		return maintenance.Change{Action: "pause", At: fixtureTime}, nil
	})

	// Then
	require.EqualError(t, err, `unknown maintenance action "pause"`)
	state, err := db.ReadMaintenance(t.Context())
	require.NoError(t, err)
	assert.Equal(t, maintenance.State{Active: true, Reason: maintenance.ReasonByHand}, state)
	var events int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM audit_events").Scan(&events))
	assert.Zero(t, events)
}

// The database refuses maintenance without a reason, a reason without
// maintenance, a reason amplop does not know, and passwords kept by anything
// but a restore's maintenance.
func TestMaintenanceRowRefused(t *testing.T) {
	for _, c := range []struct{ name, set, constraint string }{
		{"maintenance without a reason", "active = true", "maintenance_reason"},
		{"a reason without maintenance", "reason = 'restore'", "maintenance_reason"},
		{"an unknown reason", "active = true, reason = 'update'", "maintenance_reason_check"},
		{"passwords kept without maintenance", "keep_passwords = true", "maintenance_keep_passwords"},
		{"passwords kept by a maintenance started by hand", "active = true, reason = 'by-hand', keep_passwords = true", "maintenance_keep_passwords"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given no maintenance.
			_, conn := setupStorage(t)

			// When it is saved as c.name.
			_, err := conn.Exec(t.Context(), "UPDATE maintenance SET "+c.set)

			// Then
			var refused *pgconn.PgError
			require.ErrorAs(t, err, &refused)
			assert.Equal(t, c.constraint, refused.ConstraintName)
		})
	}
}
