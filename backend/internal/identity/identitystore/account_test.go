package identitystore

import (
	"strings"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

// Storage matches emails exactly; sign-in normalizes them first.
func TestReadCredentials(t *testing.T) {
	db, _ := setupStorage(t)
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(setupTestHash), CreatedAt: fixtureTime}, nil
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

func TestUsersChecks(t *testing.T) {
	conn := migratedConn(t)
	const insert = "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'test hash', $2, now())"
	longest := strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)

	_, err := conn.Exec(t.Context(), insert, longest, "admin")
	require.NoError(t, err, "254-character email")
	_, err = conn.Exec(t.Context(), insert, "member@example.com", "member")
	require.NoError(t, err)

	cases := []struct {
		name, email, role string
	}{
		{"empty email", "", "admin"},
		{"short email", "a@", "admin"},
		{"long email", "a" + longest, "admin"},
		{"uppercase ASCII in email", "Other@example.com", "admin"},
		{"unknown role", "other@example.com", "owner"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(t.Context(), insert, c.email, c.role)

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, checkViolation, pgErr.Code)
		})
	}
}

// Emails are unique exactly.
func TestUsersEmailUnique(t *testing.T) {
	const uniqueViolation = "23505"
	conn := migratedConn(t)
	const insert = "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, $2, 'member', now())"
	_, err := conn.Exec(t.Context(), insert, "admin@example.com", setupTestHash)
	require.NoError(t, err)

	_, err = conn.Exec(t.Context(), insert, "admin@example.com", setupTestHash)

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, uniqueViolation, pgErr.Code)
}

// Only ASCII letters must be lowercase, so non-ASCII case variants are
// different addresses.
func TestUsersEmailNonASCIICase(t *testing.T) {
	conn := migratedConn(t)
	const insert = "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, $2, 'member', now())"
	_, err := conn.Exec(t.Context(), insert, "élise@example.fr", setupTestHash)
	require.NoError(t, err)

	_, err = conn.Exec(t.Context(), insert, "Élise@example.fr", setupTestHash)

	require.NoError(t, err)
	assert.Equal(t, int64(2), countUsers(t, conn))
}

// A member's lock holds until its transaction ends: a second lock on the
// same member waits for it. A missing member is reported as such.
func TestLockUser(t *testing.T) {
	db, conn := setupStorage(t)
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(setupTestHash), CreatedAt: fixtureTime}, nil
	})
	require.NoError(t, err)
	holder, err := conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	held, err := lockUser(t.Context(), sqlc.New(holder), user.ID)
	require.NoError(t, err)
	assert.Equal(t, lockedUser{User: user}, held)

	second := postgrestest.Blocked(t, db.pool, func() error {
		return pgx.BeginTxFunc(t.Context(), db.pool, pgx.TxOptions{}, func(tx pgx.Tx) error {
			_, err := lockUser(t.Context(), sqlc.New(tx), user.ID)
			return err
		})
	}, "the second lock did not wait for the first")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, second))

	_, err = lockUser(t.Context(), sqlc.New(conn), memberid.From(user.ID.Int64()+1))
	require.ErrorIs(t, err, account.ErrUserNotFound)
}
