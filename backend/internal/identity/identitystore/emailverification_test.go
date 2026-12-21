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

	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/postgres"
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

	_, err := conn.Exec(t.Context(), `INSERT INTO email_verification_links (token_hash, user_id, email, created_at, expires_at)
		VALUES ($1, $2, $3, $4, $5)`, link.TokenHash[:], link.UserID, link.Email, link.CreatedAt, link.ExpiresAt)
	require.NoError(t, err)
}

// savedVerificationLinks lists every saved link, oldest first.
func savedVerificationLinks(t *testing.T, conn *pgx.Conn) []verificationLinkRow {
	t.Helper()

	rows, err := conn.Query(t.Context(), "SELECT token_hash, user_id, email, created_at, expires_at FROM email_verification_links ORDER BY created_at, user_id")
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

// Deleting a user deletes their links.
func TestEmailVerificationUserDeleted(t *testing.T) {
	_, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	insertVerificationLink(t, conn, verificationLink(user, "live", time.Hour))

	_, err := conn.Exec(t.Context(), "DELETE FROM users WHERE id = $1", user)
	require.NoError(t, err)

	assert.Empty(t, savedVerificationLinks(t, conn))
}

// Down removes the links table and the verified time column; Up adds them
// back.
func TestEmailVerificationMigrationDown(t *testing.T) {
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	err = postgres.DownTo(t.Context(), databaseSettings(url), 14)
	require.NoError(t, err)

	assert.Equal(t, [2]bool{false, false}, emailVerificationSchema(t, conn))

	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)

	assert.Equal(t, [2]bool{true, true}, emailVerificationSchema(t, conn))
}

// emailVerificationSchema reports whether the links table and the users
// column email_verified_at exist.
func emailVerificationSchema(t *testing.T, conn *pgx.Conn) [2]bool {
	t.Helper()

	var table, column bool
	const exists = `SELECT to_regclass('public.email_verification_links') IS NOT NULL,
		EXISTS (SELECT 1 FROM information_schema.columns
			WHERE table_schema = 'public' AND table_name = 'users' AND column_name = 'email_verified_at')`
	require.NoError(t, conn.QueryRow(t.Context(), exists).Scan(&table, &column))
	return [2]bool{table, column}
}

// emailVerifiedAt returns the user's email_verified_at, nil when unverified.
func emailVerifiedAt(t *testing.T, conn *pgx.Conn, userID int64) *time.Time {
	t.Helper()

	var at *time.Time
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT email_verified_at FROM users WHERE id = $1", userID).Scan(&at))
	if at != nil {
		utc := at.UTC()
		at = &utc
	}
	return at
}

// verificationRedeemRecording returns a redeem function that records the state it reads
// and answers with change and err.
func verificationRedeemRecording(seen *emailverification.RedeemState, change emailverification.RedeemChange, err error) func(emailverification.RedeemState) (emailverification.RedeemChange, error) {
	return func(state emailverification.RedeemState) (emailverification.RedeemChange, error) {
		*seen = state
		return change, err
	}
}

// A link for a verified user deletes the links and keeps the verified time,
// without an audit event.
func TestEmailVerificationRedeemAlreadyVerified(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	earlier := verificationNow.Add(-time.Hour)
	_, err := conn.Exec(t.Context(), "UPDATE users SET email_verified_at = $1 WHERE id = $2", earlier, user)
	require.NoError(t, err)
	link := verificationLink(user, "link", time.Minute)
	insertVerificationLink(t, conn, link)
	var seen emailverification.RedeemState

	err = db.RedeemEmailVerification(t.Context(), link.TokenHash, verificationRedeemRecording(&seen, emailverification.RedeemChange{}, nil))
	require.NoError(t, err)

	assert.True(t, seen.Verified)
	assert.Equal(t, &earlier, emailVerifiedAt(t, conn, user))
	assert.Empty(t, savedVerificationLinks(t, conn))
	assert.Empty(t, auditEvents(t, conn))
}

// A refused redeem changes nothing.
func TestEmailVerificationRedeemRefused(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	link := verificationLink(user, "link", time.Minute)
	insertVerificationLink(t, conn, link)
	var seen emailverification.RedeemState

	err := db.RedeemEmailVerification(t.Context(), link.TokenHash, verificationRedeemRecording(&seen, emailverification.RedeemChange{}, emailverification.ErrLinkInvalid))
	require.ErrorIs(t, err, emailverification.ErrLinkInvalid)

	assert.Nil(t, emailVerifiedAt(t, conn, user))
	assert.Equal(t, []verificationLinkRow{link}, savedVerificationLinks(t, conn))
	assert.Empty(t, auditEvents(t, conn))
}

func TestEmailVerificationRedeemUnknown(t *testing.T) {
	db, _ := setupStorage(t)
	called := false

	err := db.RedeemEmailVerification(t.Context(), sha256.Sum256([]byte("unknown")), func(emailverification.RedeemState) (emailverification.RedeemChange, error) {
		called = true
		return emailverification.RedeemChange{}, nil
	})
	require.ErrorIs(t, err, emailverification.ErrLinkInvalid)

	assert.False(t, called)
}

// Two redeems of one link take turns; the second finds it gone.
func TestEmailVerificationRedeemSerializes(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	link := verificationLink(user, "link", time.Minute)
	insertVerificationLink(t, conn, link)

	// Given a first redeem holding the user's lock.
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		return db.RedeemEmailVerification(t.Context(), link.TokenHash, func(emailverification.RedeemState) (emailverification.RedeemChange, error) {
			return emailverification.RedeemChange{VerifiedAt: &verificationNow}, pause()
		})
	})

	// When a second redeem of the same link starts and waits, then the first
	// finishes.
	secondDone := postgrestest.Blocked(t, conn, func() error {
		return db.RedeemEmailVerification(t.Context(), link.TokenHash, func(emailverification.RedeemState) (emailverification.RedeemChange, error) {
			return emailverification.RedeemChange{VerifiedAt: &verificationNow}, nil
		})
	}, "second redeem did not wait on the user lock")
	firstErr := finish()

	// Then only the first verified, and it recorded one event.
	require.NoError(t, firstErr)
	require.ErrorIs(t, <-secondDone, emailverification.ErrLinkInvalid)
	assert.Equal(t, []auditEvent{{Action: "email-verified", Target: &user}}, auditEvents(t, conn))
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
	_, err = tx.Exec(t.Context(), "SELECT 1 FROM email_verification_links WHERE token_hash = $1 FOR UPDATE", held.TokenHash[:])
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
