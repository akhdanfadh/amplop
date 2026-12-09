package identitystore

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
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

func TestAccountAuthentication(t *testing.T) {
	db, _ := setupStorage(t)
	service := account.New(db)
	const password = "a long sign-in password"
	user, err := setup.NewService(db, setupTestToken, microtime.Now).Setup(t.Context(), setup.Input{
		Token: setupTestToken, Email: "Admin@Example.COM", Password: password,
	})
	require.NoError(t, err)

	got, err := service.Authenticate(t.Context(), " \tADMIN@example.com\t", sensitive.NewText(password))

	require.NoError(t, err)
	assert.Equal(t, user, got.User)
	got, err = service.Authenticate(t.Context(), user.Email, sensitive.NewText("wrong password"))
	require.ErrorIs(t, err, account.ErrInvalidCredentials)
	assert.Zero(t, got)
	got, err = service.Authenticate(t.Context(), "missing@example.com", sensitive.NewText(password))
	require.ErrorIs(t, err, account.ErrInvalidCredentials)
	assert.Zero(t, got)
}
