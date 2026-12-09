package identitystore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/util/passwordhash"
)

// Storage matches emails exactly; the account service normalizes them first.
func TestReadCredentials(t *testing.T) {
	db, _ := setupStorage(t)
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: setupTestHash, CreatedAt: fixtureTime}, nil
	})
	require.NoError(t, err)

	row, err := db.ReadCredentials(t.Context(), "admin@example.com")

	require.NoError(t, err)
	assert.Equal(t, account.Credentials{User: user, PasswordHash: passwordhash.From(setupTestHash)}, row)
	for _, email := range []string{"ADMIN@EXAMPLE.COM", "missing@example.com"} {
		row, err = db.ReadCredentials(t.Context(), email)
		require.ErrorIs(t, err, account.ErrUserNotFound, email)
		assert.Zero(t, row)
	}
}
