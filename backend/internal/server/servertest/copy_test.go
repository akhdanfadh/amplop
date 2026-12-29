package servertest

import (
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/config"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

// [Copy.Stop] and [Copy.Crash] wait for the copy lock too, not only for the one
// on a worker's name: a restore recorded right after either would be refused.
func TestLocksHeldSeesCopyLock(t *testing.T) {
	// Given a stopped copy in the role api whose session has not ended yet.
	url := postgrestest.Migrated(t)
	db, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(db.Close)
	stopped := &Copy{deployment: &Deployment{DB: db}, Config: config.Config{Role: config.RoleAPI}}
	lock, err := postgres.HoldCopyLock(t.Context(), databaseSettings(url), "amplop api")
	require.NoError(t, err)
	t.Cleanup(lock.Release)

	// When
	held, err := stopped.locksHeld(t.Context())

	// Then
	require.NoError(t, err)
	assert.True(t, held)

	// And once the session has ended, nothing is held.
	lock.Release()
	held, err = stopped.locksHeld(t.Context())
	require.NoError(t, err)
	assert.False(t, held)
}
