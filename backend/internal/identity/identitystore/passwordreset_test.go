package identitystore

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/passwordreset"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

// passwordResetNow is the time password reset's store tests count from.
var passwordResetNow = time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)

// insertResetMember saves a verified member and returns their ID.
func insertResetMember(t *testing.T, conn *pgx.Conn) int64 {
	t.Helper()
	var id int64
	require.NoError(t, conn.QueryRow(t.Context(),
		"INSERT INTO users (email, password_hash, role, email_verified_at, created_at) VALUES ('member@example.com', 'unused', 'member', $1, $1) RETURNING id",
		passwordResetNow).Scan(&id))
	return id
}

// The cleanup deletes links expiring at or before the cutoff, at most limit
// at a time, and leaves a link another transaction holds for a later call.
func TestPasswordResetLinkCleanup(t *testing.T) {
	// Given links that expire at, before, and after the cutoff, one of
	// them held by another transaction.
	db, conn := setupStorage(t)
	member := insertResetMember(t, conn)
	for hash, expiresAt := range map[string]time.Time{
		"\\x01": passwordResetNow, "\\x02": passwordResetNow.Add(-time.Hour), "\\x03": passwordResetNow.Add(-2 * time.Hour), "\\x04": passwordResetNow.Add(time.Second),
	} {
		_, err := conn.Exec(t.Context(), `INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at)
			VALUES ($1::text::bytea, $2, 'member@example.com', $3, $4)`, hash, member, expiresAt.Add(-time.Hour), expiresAt)
		require.NoError(t, err)
	}
	tx, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `SELECT 1 FROM password_reset_links WHERE token_hash = '\x03' FOR UPDATE`)
	require.NoError(t, err)

	// When the cleanup runs one link at a time, until it deletes none.
	var batches []int
	for range 3 {
		var deleted int
		err := postgrestest.NotBlocked(t, db.pool, func() (err error) {
			deleted, err = db.DeleteExpiredPasswordResetLinks(t.Context(), passwordResetNow, 1)
			return err
		}, "the cleanup waited for the held link")
		require.NoError(t, err)
		batches = append(batches, deleted)
	}

	// Then the two expired free links go, the held and live ones stay, and
	// the held one goes once released.
	assert.Equal(t, []int{1, 1, 0}, batches)
	assert.Equal(t, []string{"03", "04"}, passwordResetLinkHashes(t, conn))
	require.NoError(t, tx.Rollback(t.Context()))
	// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
	deleted, err := db.DeleteExpiredPasswordResetLinks(t.Context(), passwordResetNow, math.MaxInt)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, []string{"04"}, passwordResetLinkHashes(t, conn))
}

// passwordResetLinkHashes returns the hash of every saved reset link in
// hex, in order.
func passwordResetLinkHashes(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(t.Context(), "SELECT encode(token_hash, 'hex') FROM password_reset_links ORDER BY 1")
	require.NoError(t, err)
	hashes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return hashes
}

// The cleanup deletes attempts whose request and link are both at or before
// the cutoff, at most limit at a time, and leaves an attempt another
// transaction holds for a later call.
func TestPasswordResetAttemptCleanup(t *testing.T) {
	// Given attempts made or linked at, before, and after the cutoff, one of
	// them held by another transaction.
	db, conn := setupStorage(t)
	member := insertResetMember(t, conn)
	old, after := passwordResetNow.Add(-time.Hour), passwordResetNow.Add(time.Second)
	for client, times := range map[string]struct{ created, linked *time.Time }{
		"192.0.2.1/32": {created: &passwordResetNow},
		"192.0.2.2/32": {created: &old, linked: &passwordResetNow},
		"192.0.2.3/32": {created: &old},
		"192.0.2.4/32": {created: &after},
		"192.0.2.5/32": {created: &old, linked: &after},
	} {
		_, err := conn.Exec(t.Context(), `INSERT INTO password_reset_attempts (client_prefix, user_id, linked_at, created_at)
			VALUES ($1, CASE WHEN $3::timestamptz IS NOT NULL THEN $2::bigint END, $3, $4)`, client, member, times.linked, times.created)
		require.NoError(t, err)
	}
	tx, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `SELECT 1 FROM password_reset_attempts WHERE client_prefix = '192.0.2.3/32' FOR UPDATE`)
	require.NoError(t, err)

	// When the cleanup runs one attempt at a time, until it deletes none.
	var batches []int
	for range 3 {
		var deleted int
		err := postgrestest.NotBlocked(t, db.pool, func() (err error) {
			deleted, err = db.DeleteOldPasswordResetAttempts(t.Context(), passwordResetNow, 1)
			return err
		}, "the cleanup waited for the held attempt")
		require.NoError(t, err)
		batches = append(batches, deleted)
	}

	// Then the two old free attempts go, the held and newer ones stay, and
	// the held one goes once released.
	assert.Equal(t, []int{1, 1, 0}, batches)
	assert.Equal(t, []string{"192.0.2.3/32", "192.0.2.4/32", "192.0.2.5/32"}, passwordResetClients(t, conn))
	require.NoError(t, tx.Rollback(t.Context()))
	// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
	deleted, err := db.DeleteOldPasswordResetAttempts(t.Context(), passwordResetNow, math.MaxInt)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, []string{"192.0.2.4/32", "192.0.2.5/32"}, passwordResetClients(t, conn))
}

// passwordResetClients returns the client prefix of every saved reset
// attempt, in order.
func passwordResetClients(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(t.Context(), "SELECT client_prefix FROM password_reset_attempts ORDER BY 1")
	require.NoError(t, err)
	clients, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return clients
}

// A request reads only the client's attempts made after since; older ones
// stay for the cleanup.
func TestPasswordResetRequestWindow(t *testing.T) {
	// Given attempts of one client at and after since, and another client's.
	db, conn := setupStorage(t)
	since := passwordResetNow.Add(-24 * time.Hour)
	inside := since.Add(time.Second)
	for _, attempt := range []struct {
		client    string
		createdAt time.Time
	}{{"192.0.2.1/32", since}, {"192.0.2.1/32", inside}, {"192.0.2.2/32", since.Add(time.Minute)}} {
		_, err := conn.Exec(t.Context(), "INSERT INTO password_reset_attempts (client_prefix, created_at) VALUES ($1, $2)", attempt.client, attempt.createdAt)
		require.NoError(t, err)
	}
	refused := errors.New("refused by the test")
	var seen []time.Time

	// When the client asks again.
	err := db.RecordPasswordResetRequest(t.Context(), "192.0.2.1/32", "kate@example.org", since, func(times []time.Time) (time.Time, error) {
		seen = times
		return time.Time{}, refused
	})

	// Then the check sees the one attempt after since, and its refusal saves
	// nothing.
	require.ErrorIs(t, err, refused)
	assert.Equal(t, []time.Time{inside}, seen)
	assert.Equal(t, []string{"192.0.2.1/32", "192.0.2.1/32", "192.0.2.2/32"}, passwordResetClients(t, conn))
}

// A link step reads only the links saved for its account after since, by
// the time each link was saved and not the time it was asked for; older
// ones stay for the cleanup.
func TestPasswordResetLinkWindow(t *testing.T) {
	// Given two links of one member, both asked for before since, one saved
	// at since and one after it.
	db, conn := setupStorage(t)
	member := insertResetMember(t, conn)
	since := passwordResetNow.Add(-24 * time.Hour)
	inside := since.Add(time.Second)
	for _, linkedAt := range []time.Time{since, inside} {
		_, err := conn.Exec(t.Context(), "INSERT INTO password_reset_attempts (client_prefix, user_id, linked_at, created_at) VALUES ('192.0.2.1/32', $1, $2, $3)",
			member, linkedAt, since.Add(-time.Hour))
		require.NoError(t, err)
	}
	refused := errors.New("refused by the test")
	var seen []time.Time

	// When a link step runs for the member.
	err := db.CreatePasswordResetLink(t.Context(), 1, memberid.From(member), since, func(state passwordreset.LinkState) (passwordreset.Link, error) {
		seen = state.LinksSent
		return passwordreset.Link{}, refused
	})

	// Then it counts the one link saved after since, and its refusal saves
	// nothing.
	require.ErrorIs(t, err, refused)
	assert.Equal(t, []time.Time{inside}, seen)
	assert.Empty(t, passwordResetLinkHashes(t, conn))
}
