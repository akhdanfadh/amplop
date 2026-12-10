package identitystore

import (
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

// beforeEmailAddressMigration is the version before addresses were lowercased.
const beforeEmailAddressMigration = 15

// The migration lowercases the ASCII letters of every saved address and
// leaves other letters and missing addresses alone.
func TestEmailAddressMigration(t *testing.T) {
	// Given addresses saved in mixed case before the migration.
	url := postgrestest.MigratedTo(t, beforeEmailAddressMigration)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	admin := verificationUser(t, conn, "Admin@Example.COM")
	verificationUser(t, conn, "ÉLise@Example.FR")
	// Before 00023 renamed it, the link's email column was address.
	link := verificationLink(admin, "link", time.Hour)
	_, err = conn.Exec(t.Context(), `INSERT INTO email_verification_links (token_hash, user_id, address, created_at, expires_at)
		VALUES ($1, $2, 'Admin@Example.COM', $3, $4)`, link.TokenHash[:], link.UserID, link.CreatedAt, link.ExpiresAt)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), `INSERT INTO sign_in_attempts (email, client_addr, created_at)
		VALUES ('Admin@Example.COM', '192.0.2.1', now()), (NULL, '192.0.2.1', now())`)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), `INSERT INTO system_email (host, port, security, from_address, from_name)
		VALUES ('localhost', 1025, 'none', 'Amplop@Example.COM', 'amplop')`)
	require.NoError(t, err)

	// When the migration runs.
	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)

	// Then each address keeps only its non-ASCII letters' case.
	assert.Equal(t, []string{"admin@example.com", "Élise@example.fr"}, queryStrings[string](t, conn, "SELECT email FROM users ORDER BY id"))
	assert.Equal(t, []string{"admin@example.com"}, queryStrings[string](t, conn, "SELECT email FROM email_verification_links"))
	assert.Equal(t, []*string{new("admin@example.com"), nil}, queryStrings[*string](t, conn, "SELECT email FROM sign_in_attempts ORDER BY id"))
	assert.Equal(t, []string{"amplop@example.com"}, queryStrings[string](t, conn, "SELECT from_address FROM system_email"))
}

// Down restores uniqueness that ignores case and allows uppercase again;
// Up applies again afterwards.
func TestEmailAddressMigrationDown(t *testing.T) {
	// Given a user saved after the migration.
	const uniqueViolation = "23505"
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	verificationUser(t, conn, "admin@example.com")

	// When the migration is undone.
	err = postgres.DownTo(t.Context(), databaseSettings(url), beforeEmailAddressMigration)
	require.NoError(t, err)

	// Then a case variant of that user's email is refused, and a new
	// uppercase email is allowed.
	_, err = conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('ADMIN@example.com', 'unused', 'member', now())")
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, uniqueViolation, pgErr.Code)
	verificationUser(t, conn, "Other@example.com")

	// And applying the migration again lowercases it.
	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)
	assert.Equal(t, []string{"admin@example.com", "other@example.com"}, queryStrings[string](t, conn, "SELECT email FROM users ORDER BY id"))
}

// queryStrings returns the single text column of every row sql returns.
func queryStrings[T string | *string](t *testing.T, conn *pgx.Conn, sql string) []T {
	t.Helper()

	rows, err := conn.Query(t.Context(), sql)
	require.NoError(t, err)
	values, err := pgx.CollectRows(rows, pgx.RowTo[T])
	require.NoError(t, err)
	return values
}
