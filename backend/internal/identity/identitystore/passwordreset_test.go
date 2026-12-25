package identitystore

import (
	"errors"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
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
	assert.Equal(t, []string{"192.0.2.3/32", "192.0.2.4/32", "192.0.2.5/32"}, resetRequestClients(t, conn))
	require.NoError(t, tx.Rollback(t.Context()))
	// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
	deleted, err := db.DeleteOldPasswordResetAttempts(t.Context(), passwordResetNow, math.MaxInt)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, []string{"192.0.2.4/32", "192.0.2.5/32"}, resetRequestClients(t, conn))
}

// A request counts only its client's requests still in the window; older
// ones stay for the cleanup.
func TestPasswordResetRequestWindow(t *testing.T) {
	// Given two requests of one client, one that has just left the window
	// and one a second newer, and another client's.
	db, conn := setupStorage(t)
	left := passwordResetNow.Add(-resetRequestWindow)
	inside := left.Add(time.Second)
	saveResetRequest(t, conn, "192.0.2.1/32", left)
	saveResetRequest(t, conn, "192.0.2.1/32", inside)
	saveResetRequest(t, conn, "192.0.2.2/32", left.Add(time.Minute))
	refused := errors.New("refused by the test")
	var seen []time.Time

	// When the client asks again.
	err := requestReset(t, db, "192.0.2.1/32", passwordResetNow, func(earlier []time.Time) error {
		seen = earlier
		return refused
	})

	// Then the check sees the client's newer request alone, and its refusal
	// saves nothing.
	require.ErrorIs(t, err, refused)
	assert.Equal(t, []time.Time{inside}, seen)
	assert.Equal(t, []string{"192.0.2.1/32", "192.0.2.1/32", "192.0.2.2/32"}, resetRequestClients(t, conn))
}

// A link step counts only its account's links still in the window; older
// ones stay for the cleanup.
func TestPasswordResetLinkWindow(t *testing.T) {
	// Given two links of one member, one that has just left the window and
	// one a second newer.
	db, conn := setupStorage(t)
	member := insertResetMember(t, conn)
	left := passwordResetNow.Add(-resetLinkWindow)
	inside := left.Add(time.Second)
	saveResetLink(t, conn, member, left)
	saveResetLink(t, conn, member, inside)
	refused := errors.New("refused by the test")
	var seen []time.Time

	// When a link step runs for the member.
	err := createResetLink(t, db, member, passwordResetNow, func(earlier []time.Time) error {
		seen = earlier
		return refused
	})

	// Then it counts the newer link alone, and its refusal saves nothing.
	require.ErrorIs(t, err, refused)
	assert.Equal(t, []time.Time{inside}, seen)
	assert.Empty(t, passwordResetLinkHashes(t, conn))
}
