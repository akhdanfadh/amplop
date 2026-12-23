package account_test

import (
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/sensitive"
)

// An unknown email's password is checked against the dummy hash, whose work
// TestDummyPasswordHash holds: when that hash cannot be read, the check's
// own error comes back.
func TestAuthenticateUnknownEmailHashes(t *testing.T) {
	// Given no account, and a dummy hash the check refuses.
	pool, err := postgres.Open(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	accounts := account.New(identitystore.New(pool, nil), passwordhash.NewBudget(0))
	accounts.SetUnknownHash(passwordhash.From("unreadable"))

	// When someone signs in with an unknown email.
	_, err = accounts.Authenticate(t.Context(), "nobody@example.com", sensitive.NewText("a wrong password"))

	// Then the check of the dummy hash ran.
	require.ErrorIs(t, err, passwordhash.ErrInvalidHash)
}
