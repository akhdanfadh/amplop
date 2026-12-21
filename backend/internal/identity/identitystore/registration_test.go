package identitystore

import (
	"maps"
	"math"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/registration"
	"amplop/internal/infra/postgres/postgrestest"
)

func TestRegistrationChecks(t *testing.T) {
	conn := migratedConn(t)
	var pgErr *pgconn.PgError

	_, err := conn.Exec(t.Context(), "INSERT INTO registration (open) VALUES (true)")
	require.ErrorAs(t, err, &pgErr, "the table holds one row")
	assert.Equal(t, uniqueViolation, pgErr.Code)

	_, err = conn.Exec(t.Context(), "INSERT INTO registration (id) VALUES (false)")
	require.ErrorAs(t, err, &pgErr, "only the true key is allowed")
	assert.Equal(t, checkViolation, pgErr.Code)
}

var requestNow = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

// registrationLinkHashes lists the saved registration links' emails by hash.
func registrationLinkHashes(t *testing.T, conn *pgx.Conn) map[string]string {
	t.Helper()

	rows, err := conn.Query(t.Context(), "SELECT encode(token_hash, 'hex'), email FROM registration_links")
	require.NoError(t, err)
	links := map[string]string{}
	for rows.Next() {
		var hash, email string
		require.NoError(t, rows.Scan(&hash, &email))
		links[hash] = email
	}
	require.NoError(t, rows.Err())
	return links
}

func TestRegistrationLinkChecks(t *testing.T) {
	conn := migratedConn(t)
	for _, c := range []struct{ name, sql string }{
		{"uppercase link email", "INSERT INTO registration_links (token_hash, email, created_at, expires_at) VALUES ('\\x01', 'A@example.org', now(), now())"},
		{"uppercase attempt email", "INSERT INTO registration_attempts (email, client_prefix, outcome, created_at) VALUES ('A@example.org', '192.0.2.1', 'link', now())"},
		{"unknown outcome", "INSERT INTO registration_attempts (email, client_prefix, outcome, created_at) VALUES ('a@example.org', '192.0.2.1', 'sent', now())"},
	} {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(t.Context(), c.sql)

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, checkViolation, pgErr.Code)
		})
	}
}

// The cleanup deletes links expiring at or before the cutoff, at most limit
// at a time, and leaves a link another transaction holds for a later call.
func TestRegistrationLinkCleanup(t *testing.T) {
	// Given links that expire at, before, and after the cutoff, one of
	// them held by another transaction.
	db, conn := setupStorage(t)
	for hash, expiresAt := range map[string]time.Time{
		"\\x01": requestNow, "\\x02": requestNow.Add(-time.Hour), "\\x03": requestNow.Add(-2 * time.Hour), "\\x04": requestNow.Add(time.Second),
	} {
		_, err := conn.Exec(t.Context(), "INSERT INTO registration_links (token_hash, email, created_at, expires_at) VALUES ($1::text::bytea, 'a@example.org', $2, $3)",
			hash, expiresAt.Add(-24*time.Hour), expiresAt)
		require.NoError(t, err)
	}
	tx, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `SELECT 1 FROM registration_links WHERE token_hash = '\x03' FOR UPDATE`)
	require.NoError(t, err)

	// When the cleanup runs one link at a time, until it deletes none.
	var batches []int
	for range 3 {
		var deleted int
		err := postgrestest.NotBlocked(t, db.pool, func() (err error) {
			deleted, err = db.DeleteExpiredRegistrationLinks(t.Context(), requestNow, 1)
			return err
		}, "the cleanup waited for the held link")
		require.NoError(t, err)
		batches = append(batches, deleted)
	}

	// Then the two expired free links go, the held and live ones stay, and
	// the held one goes once released.
	assert.Equal(t, []int{1, 1, 0}, batches)
	assert.ElementsMatch(t, []string{"03", "04"}, slices.Collect(maps.Keys(registrationLinkHashes(t, conn))))
	require.NoError(t, tx.Rollback(t.Context()))
	// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
	deleted, err := db.DeleteExpiredRegistrationLinks(t.Context(), requestNow, math.MaxInt)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.ElementsMatch(t, []string{"04"}, slices.Collect(maps.Keys(registrationLinkHashes(t, conn))))
}

// The cleanup deletes attempts made at or before the cutoff, at most limit
// at a time, and leaves an attempt another transaction holds for a later
// call.
func TestRegistrationAttemptCleanup(t *testing.T) {
	// Given attempts made at, before, and after the cutoff, one of them
	// held by another transaction.
	db, conn := setupStorage(t)
	for client, createdAt := range map[string]time.Time{
		"192.0.2.1/32": requestNow, "192.0.2.2/32": requestNow.Add(-time.Hour), "192.0.2.3/32": requestNow.Add(-2 * time.Hour), "192.0.2.4/32": requestNow.Add(time.Second),
	} {
		_, err := conn.Exec(t.Context(), "INSERT INTO registration_attempts (email, client_prefix, outcome, created_at) VALUES ('a@example.org', $1, 'link', $2)",
			client, createdAt)
		require.NoError(t, err)
	}
	tx, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `SELECT 1 FROM registration_attempts WHERE client_prefix = '192.0.2.3/32' FOR UPDATE`)
	require.NoError(t, err)

	// When the cleanup runs one attempt at a time, until it deletes none.
	var batches []int
	for range 3 {
		var deleted int
		err := postgrestest.NotBlocked(t, db.pool, func() (err error) {
			deleted, err = db.DeleteOldRegistrationAttempts(t.Context(), requestNow, 1)
			return err
		}, "the cleanup waited for the held attempt")
		require.NoError(t, err)
		batches = append(batches, deleted)
	}

	// Then the two old free attempts go, the held and newer ones stay, and
	// the held one goes once released.
	assert.Equal(t, []int{1, 1, 0}, batches)
	assert.ElementsMatch(t, []string{"192.0.2.3/32", "192.0.2.4/32"}, registrationAttemptClients(t, conn))
	require.NoError(t, tx.Rollback(t.Context()))
	// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
	deleted, err := db.DeleteOldRegistrationAttempts(t.Context(), requestNow, math.MaxInt)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, []string{"192.0.2.4/32"}, registrationAttemptClients(t, conn))
}

// registrationAttemptClients returns the client prefix of every saved
// registration attempt.
func registrationAttemptClients(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(t.Context(), "SELECT client_prefix FROM registration_attempts")
	require.NoError(t, err)
	clients, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return clients
}

// A request reads only the attempts made after since; older ones stay for
// the cleanup.
func TestRegistrationRequestWindow(t *testing.T) {
	db, conn := setupStorage(t)
	since := requestNow.Add(-24 * time.Hour)
	for client, createdAt := range map[string]time.Time{"192.0.2.1/32": since, "192.0.2.2/32": since.Add(time.Second)} {
		_, err := conn.Exec(t.Context(), "INSERT INTO registration_attempts (email, client_prefix, outcome, created_at) VALUES ('a@example.org', $1, 'link', $2)",
			client, createdAt)
		require.NoError(t, err)
	}
	var seen []string

	err := db.RequestRegistration(t.Context(), "b@example.org", since, func(state registration.RequestState) (registration.RequestChange, error) {
		for _, attempt := range state.Attempts {
			seen = append(seen, attempt.ClientPrefix)
		}
		return registration.RequestChange{Attempt: registration.Attempt{Email: "b@example.org", ClientPrefix: "192.0.2.3/32", Outcome: registration.OutcomeSkipped, CreatedAt: requestNow}}, nil
	})

	require.NoError(t, err)
	assert.Equal(t, []string{"192.0.2.2/32"}, seen)
	assert.ElementsMatch(t, []string{"192.0.2.1/32", "192.0.2.2/32", "192.0.2.3/32"}, registrationAttemptClients(t, conn))
}
