package identitystore

import (
	"context"
	"crypto/sha256"
	"math"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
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

// verificationSystemEmail saves settings that need no sign-in.
func verificationSystemEmail(t *testing.T, conn *pgx.Conn) {
	t.Helper()

	_, err := conn.Exec(t.Context(), `INSERT INTO system_email (host, port, security, from_address, from_name)
		VALUES ('localhost', 1025, 'none', 'amplop@localhost', 'amplop')`)
	require.NoError(t, err)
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

// link returns the row as the [emailverification.Link] the store reads.
func (r verificationLinkRow) link() emailverification.Link {
	return emailverification.Link{TokenHash: r.TokenHash, UserID: r.UserID, Email: r.Email, CreatedAt: r.CreatedAt, ExpiresAt: r.ExpiresAt}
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

// verificationRequestRecording returns a create function that records the state it reads
// and saves link.
func verificationRequestRecording(seen *emailverification.RequestState, link verificationLinkRow) func(emailverification.RequestState) (emailverification.RequestChange, error) {
	return func(state emailverification.RequestState) (emailverification.RequestChange, error) {
		*seen = state
		return emailverification.RequestChange{Link: link.link()}, nil
	}
}

// A request reads the user's state and saves the new link, keeping the
// others.
func TestEmailVerificationRequest(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	other := verificationUser(t, conn, "other@example.com")
	verificationSystemEmail(t, conn)
	expired, live := verificationLink(user, "expired", 24*time.Hour), verificationLink(user, "live", time.Hour)
	othersExpired := verificationLink(other, "other", 48*time.Hour)
	for _, link := range []verificationLinkRow{expired, live, othersExpired} {
		insertVerificationLink(t, conn, link)
	}
	added := verificationLink(user, "added", 0)
	var seen emailverification.RequestState

	err := db.RequestEmailVerification(t.Context(), memberid.From(user), verificationRequestRecording(&seen, added))
	require.NoError(t, err)

	assert.Equal(t, "user@example.com", seen.Email)
	assert.False(t, seen.Verified)
	assert.True(t, seen.MailConfigured)
	assert.ElementsMatch(t, []time.Time{expired.CreatedAt, live.CreatedAt}, utcTimes(seen.LinksCreatedAt))
	assert.Equal(t, []verificationLinkRow{othersExpired, expired, live, added}, savedVerificationLinks(t, conn))
}

func TestEmailVerificationRequestState(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	_, err := conn.Exec(t.Context(), "UPDATE users SET email_verified_at = now() WHERE id = $1", user)
	require.NoError(t, err)
	var seen emailverification.RequestState

	err = db.RequestEmailVerification(t.Context(), memberid.From(user), verificationRequestRecording(&seen, verificationLink(user, "added", 0)))
	require.NoError(t, err)

	assert.True(t, seen.Verified)
	assert.False(t, seen.MailConfigured, "no system email is saved")
	assert.Empty(t, seen.LinksCreatedAt)
}

// A refused request changes nothing.
func TestEmailVerificationRequestRefused(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	expired := verificationLink(user, "expired", 48*time.Hour)
	insertVerificationLink(t, conn, expired)

	err := db.RequestEmailVerification(t.Context(), memberid.From(user), func(emailverification.RequestState) (emailverification.RequestChange, error) {
		return emailverification.RequestChange{}, emailverification.ErrThrottled
	})
	require.ErrorIs(t, err, emailverification.ErrThrottled)

	assert.Equal(t, []verificationLinkRow{expired}, savedVerificationLinks(t, conn))
}

func TestEmailVerificationRequestMissingUser(t *testing.T) {
	db, _ := setupStorage(t)
	called := false

	err := db.RequestEmailVerification(t.Context(), memberid.From(404), func(emailverification.RequestState) (emailverification.RequestChange, error) {
		called = true
		return emailverification.RequestChange{}, nil
	})
	require.ErrorIs(t, err, account.ErrUserNotFound)

	assert.False(t, called)
}

// Requests for one user wait for each other, so the second counts the
// first's link and parallel requests cannot pass the throttle.
func TestEmailVerificationRequestSerializes(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	first := verificationLink(user, "first", time.Minute)
	var seen emailverification.RequestState

	// Given a first request holding the user's lock.
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		return db.RequestEmailVerification(t.Context(), memberid.From(user), func(emailverification.RequestState) (emailverification.RequestChange, error) {
			return emailverification.RequestChange{Link: first.link()}, pause()
		})
	})

	// When a second request starts and waits, then the first finishes.
	secondDone := postgrestest.Blocked(t, conn, func() error {
		return db.RequestEmailVerification(t.Context(), memberid.From(user), verificationRequestRecording(&seen, verificationLink(user, "second", 0)))
	}, "second request did not wait on the user lock")
	firstErr := finish()

	// Then the second request read the first's link.
	require.NoError(t, firstErr)
	require.NoError(t, <-secondDone)
	assert.Equal(t, []time.Time{first.CreatedAt}, utcTimes(seen.LinksCreatedAt))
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

// utcTimes returns times converted to UTC.
func utcTimes(times []time.Time) []time.Time {
	out := make([]time.Time, len(times))
	for i, at := range times {
		out[i] = at.UTC()
	}
	return out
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

// Redeeming reads the link and its user, saves the verified time with an
// audit event, and deletes all the user's links; other users' links stay.
func TestEmailVerificationRedeem(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	other := verificationUser(t, conn, "other@example.com")
	redeemed := verificationLink(user, "redeemed", time.Hour)
	othersLink := verificationLink(other, "other", time.Hour)
	for _, link := range []verificationLinkRow{redeemed, verificationLink(user, "live", time.Minute), verificationLink(user, "expired", 48*time.Hour), othersLink} {
		insertVerificationLink(t, conn, link)
	}
	var seen emailverification.RedeemState

	err := db.RedeemEmailVerification(t.Context(), redeemed.TokenHash, verificationRedeemRecording(&seen, emailverification.RedeemChange{VerifiedAt: &verificationNow}, nil))
	require.NoError(t, err)

	assert.Equal(t, emailverification.RedeemState{Link: redeemed.link(), Email: "user@example.com"}, seen)
	assert.Equal(t, &verificationNow, emailVerifiedAt(t, conn, user))
	assert.Nil(t, emailVerifiedAt(t, conn, other))
	assert.Equal(t, []verificationLinkRow{othersLink}, savedVerificationLinks(t, conn))
	assert.Equal(t, []auditEvent{{Action: "email-verified", Target: &user}}, auditEvents(t, conn))
	assert.Equal(t, []time.Time{verificationNow}, auditTimes(t, conn, "email-verified"))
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

// verificationSecret returns the secret in a verification email's link.
func verificationSecret(t *testing.T, body string) string {
	t.Helper()

	_, after, ok := strings.Cut(body, "/verify-email#secret=")
	require.True(t, ok, "the body has a link")
	secret, _, _ := strings.Cut(after, "\n")
	return secret
}

// verificationService runs the service on db with its clock at *now.
func verificationService(db *DB, mailer *verificationMailer, now *time.Time) *emailverification.Service {
	return emailverification.New(db, mailer, &url.URL{Scheme: "https", Host: "mail.example.com"}, func() time.Time { return *now })
}

// Through the service: an older live link works, and redeeming it deletes the
// newer one.
func TestEmailVerificationServiceRedeem(t *testing.T) {
	db, conn := setupStorage(t)
	user := verificationUser(t, conn, "user@example.com")
	verificationSystemEmail(t, conn)
	mailer, now := &verificationMailer{}, verificationNow
	service := verificationService(db, mailer, &now)
	for range 2 {
		_, err := service.Request(t.Context(), memberid.From(user))
		require.NoError(t, err)
	}
	now = now.Add(time.Hour)

	err := service.Redeem(t.Context(), sensitive.NewText(verificationSecret(t, mailer.bodies[0])))
	require.NoError(t, err)

	assert.Equal(t, &now, emailVerifiedAt(t, conn, user))
	assert.Empty(t, savedVerificationLinks(t, conn))
}

// Through the service: an expired link, or one sent to an old address, does
// not verify.
func TestEmailVerificationServiceRedeemRefused(t *testing.T) {
	for _, c := range []struct {
		name   string
		after  time.Duration
		change string
	}{
		{"expired", 24 * time.Hour, ""},
		{"address changed", time.Minute, "UPDATE users SET email = 'new@example.com'"},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, conn := setupStorage(t)
			user := verificationUser(t, conn, "user@example.com")
			verificationSystemEmail(t, conn)
			mailer, now := &verificationMailer{}, verificationNow
			service := verificationService(db, mailer, &now)
			_, err := service.Request(t.Context(), memberid.From(user))
			require.NoError(t, err)
			if c.change != "" {
				_, err := conn.Exec(t.Context(), c.change)
				require.NoError(t, err)
			}
			now = now.Add(c.after)

			err = service.Redeem(t.Context(), sensitive.NewText(verificationSecret(t, mailer.bodies[0])))
			require.ErrorIs(t, err, emailverification.ErrLinkInvalid)

			assert.Nil(t, emailVerifiedAt(t, conn, user))
		})
	}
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
