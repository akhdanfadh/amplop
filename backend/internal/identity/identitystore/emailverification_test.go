package identitystore

import (
	"context"
	"crypto/sha256"
	"math"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/infra/postgres/postgrestest"
)

var verificationNow = time.Date(2026, 11, 1, 12, 0, 0, 0, time.UTC)

// verificationUser adds a user with email and returns their ID.
func verificationUser(t *testing.T, conn *pgx.Conn, email string) int64 {
	t.Helper()

	var id int64
	require.NoError(t, conn.QueryRow(t.Context(),
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'unused', 'member', now()) RETURNING id", email).Scan(&id))
	return id
}

// verificationLinkRow is a row of email_verification_links, which the tests
// write and read by SQL.
type verificationLinkRow struct {
	TokenHash [sha256.Size]byte
	UserID    int64
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// verificationLink is a link for userID named by seed, created age before
// [verificationNow].
func verificationLink(userID int64, seed string, age time.Duration) verificationLinkRow {
	createdAt := verificationNow.Add(-age)
	return verificationLinkRow{
		TokenHash: sha256.Sum256([]byte(seed)), UserID: userID, Email: "user@example.com",
		CreatedAt: createdAt, ExpiresAt: createdAt.Add(24 * time.Hour),
	}
}

// insertVerificationLink saves link directly.
func insertVerificationLink(t *testing.T, conn *pgx.Conn, link verificationLinkRow) {
	t.Helper()

	_, err := conn.Exec(t.Context(), `INSERT INTO transient.email_verification_links (token_hash, user_id, email, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5)`, link.TokenHash[:], link.UserID, link.Email, link.CreatedAt, link.ExpiresAt)
	require.NoError(t, err)
}

// savedVerificationLinks lists every saved link, oldest first.
func savedVerificationLinks(t *testing.T, conn *pgx.Conn) []verificationLinkRow {
	t.Helper()

	rows, err := conn.Query(t.Context(), "SELECT token_hash, user_id, email, created_at, expires_at FROM transient.email_verification_links ORDER BY created_at, user_id")
	require.NoError(t, err)
	links, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (verificationLinkRow, error) {
		var link verificationLinkRow
		var hash []byte
		err := row.Scan(&hash, &link.UserID, &link.Email, &link.CreatedAt, &link.ExpiresAt)
		copy(link.TokenHash[:], hash)
		link.CreatedAt, link.ExpiresAt = link.CreatedAt.UTC(), link.ExpiresAt.UTC()
		return link, err
	})
	require.NoError(t, err)
	return links
}

// verificationMailer keeps the body of each message.
type verificationMailer struct{ bodies []string }

func (b *verificationMailer) Send(_ context.Context, outgoing systememail.Outgoing) (int64, error) {
	b.bodies = append(b.bodies, outgoing.Body.Reveal())
	return 1, nil
}

// The cleanup deletes links expiring at or before the cutoff, at most limit
// at a time, and leaves a link another transaction holds for a later call.
func TestEmailVerificationCleanup(t *testing.T) {
	// Given links that expire at, before, and after the cutoff, one of
	// them held by another transaction.
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "member@example.org")
	live := verificationLink(user, "live", 23*time.Hour)
	held := verificationLink(user, "held", 26*time.Hour)
	for _, link := range []verificationLinkRow{
		verificationLink(user, "at", 24*time.Hour), verificationLink(user, "before", 25*time.Hour), held, live,
	} {
		insertVerificationLink(t, conn, link)
	}
	tx, err := conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), "SELECT 1 FROM transient.email_verification_links WHERE token_hash = $1 FOR UPDATE", held.TokenHash[:])
	require.NoError(t, err)

	// When the cleanup runs one link at a time, until it deletes none.
	var batches []int
	for range 3 {
		var deleted int
		err := postgrestest.NotBlocked(t, db.pool, func() (err error) {
			deleted, err = db.DeleteExpiredEmailVerificationLinks(t.Context(), verificationNow, 1)
			return err
		}, "the cleanup waited for the held link")
		require.NoError(t, err)
		batches = append(batches, deleted)
	}

	// Then the two expired free links go, the held and live ones stay, and
	// the held one goes once released.
	assert.Equal(t, []int{1, 1, 0}, batches)
	assert.Equal(t, []verificationLinkRow{held, live}, savedVerificationLinks(t, conn))
	require.NoError(t, tx.Rollback(t.Context()))
	// The largest limit reaches the clamp to PostgreSQL's 32-bit LIMIT.
	deleted, err := db.DeleteExpiredEmailVerificationLinks(t.Context(), verificationNow, math.MaxInt)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.Equal(t, []verificationLinkRow{live}, savedVerificationLinks(t, conn))
}
