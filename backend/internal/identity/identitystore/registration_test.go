package identitystore

import (
	"crypto/sha256"
	"errors"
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
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/randomsecret"
)

// systemEmailTest is whether saved system email settings passed a test.
type systemEmailTest int

const (
	untested systemEmailTest = iota
	tested
)

// saveSystemEmail stores system email settings with the given test result.
func saveSystemEmail(t *testing.T, conn *pgx.Conn, test systemEmailTest) {
	t.Helper()

	_, err := conn.Exec(t.Context(), `INSERT INTO system_email (host, port, security, from_address, from_name, tested_at)
		VALUES ('localhost', 1025, 'none', 'amplop@localhost', 'amplop', CASE WHEN $1 THEN now() END)
		ON CONFLICT (id) DO UPDATE SET tested_at = EXCLUDED.tested_at`, test == tested)
	require.NoError(t, err)
}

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

// openRegistration opens registration with tested system email.
func openRegistration(t *testing.T, conn *pgx.Conn) {
	t.Helper()

	saveSystemEmail(t, conn, tested)
	_, err := conn.Exec(t.Context(), "UPDATE registration SET open = true")
	require.NoError(t, err)
}

// requestRegistration calls [DB.RequestRegistration] for email with since one
// day before [requestNow], returns what create saw, and saves change.
func requestRegistration(t *testing.T, db *DB, email string, change registration.RequestChange) registration.RequestState {
	t.Helper()

	var seen registration.RequestState
	require.NoError(t, db.RequestRegistration(t.Context(), email, requestNow.Add(-24*time.Hour), func(state registration.RequestState) (registration.RequestChange, error) {
		seen = state
		return change, nil
	}))
	return seen
}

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

// A request deletes attempts at or before since and leaves expired links
// to the cleanup job; a refused one deletes nothing.
func TestRegistrationRequestOldAttempts(t *testing.T) {
	for _, c := range []struct {
		name    string
		refused error
	}{
		{"accepted", nil},
		{"refused", registration.ErrThrottled},
	} {
		t.Run(c.name, func(t *testing.T) {
			db, conn := setupStorage(t)
			user := verificationUser(t, conn, "member@example.org")
			for _, row := range []struct {
				sql  string
				args []any
			}{
				{"INSERT INTO registration_links (token_hash, email, created_at, expires_at) VALUES ('\\x01', 'a@example.org', $1, $2)", []any{requestNow.Add(-24 * time.Hour), requestNow}},
				{"INSERT INTO email_verification_links (token_hash, user_id, email, created_at, expires_at) VALUES ('\\x03', $1, 'member@example.org', $2, $2)", []any{user, requestNow}},
				{"INSERT INTO registration_attempts (email, client_prefix, outcome, created_at) VALUES ('a@example.org', '192.0.2.1', 'link', $1)", []any{requestNow.Add(-24 * time.Hour)}},
				{"INSERT INTO registration_attempts (email, client_prefix, outcome, created_at) VALUES ('a@example.org', '192.0.2.1', 'link', $1)", []any{requestNow.Add(-24*time.Hour + time.Second)}},
			} {
				_, err := conn.Exec(t.Context(), row.sql, row.args...)
				require.NoError(t, err)
			}
			attempt := registration.Attempt{Email: "b@example.org", ClientPrefix: "192.0.2.2", Outcome: registration.OutcomeSkipped, CreatedAt: requestNow}

			var seen []registration.Attempt
			err := db.RequestRegistration(t.Context(), "b@example.org", requestNow.Add(-24*time.Hour), func(state registration.RequestState) (registration.RequestChange, error) {
				seen = state.Attempts
				return registration.RequestChange{Attempt: attempt}, c.refused
			})
			require.ErrorIs(t, err, c.refused)

			assert.Len(t, seen, 1, "attempts at or before since are not read")
			var links, verifications, oldAttempts, attempts int
			require.NoError(t, conn.QueryRow(t.Context(), `SELECT
				(SELECT count(*) FROM registration_links),
				(SELECT count(*) FROM email_verification_links),
				(SELECT count(*) FROM registration_attempts WHERE created_at <= $1),
				(SELECT count(*) FROM registration_attempts)`, requestNow.Add(-24*time.Hour)).Scan(&links, &verifications, &oldAttempts, &attempts))
			want := []int{1, 1, 0, 2} // the old attempt goes; the new one is recorded
			if c.refused != nil {
				want = []int{1, 1, 1, 2} // a refused request changes nothing
			}
			assert.Equal(t, want, []int{links, verifications, oldAttempts, attempts})
		})
	}
}

// Requests take turns: the second sees the first's attempt, so the instance
// limit counts every request.
func TestRegistrationRequestSerializes(t *testing.T) {
	db, _ := setupStorage(t)
	first := registration.Attempt{Email: "a@example.org", ClientPrefix: "192.0.2.1", Outcome: registration.OutcomeLink, CreatedAt: requestNow}
	var seen []registration.Attempt

	finish := postgrestest.HoldInCallback(t, db.pool, func(pause func() error) error {
		return db.RequestRegistration(t.Context(), "a@example.org", requestNow.Add(-24*time.Hour), func(registration.RequestState) (registration.RequestChange, error) {
			return registration.RequestChange{Attempt: first}, pause()
		})
	})
	secondDone := postgrestest.Blocked(t, db.pool, func() error {
		return db.RequestRegistration(t.Context(), "b@example.org", requestNow.Add(-24*time.Hour), func(state registration.RequestState) (registration.RequestChange, error) {
			seen = state.Attempts
			return registration.RequestChange{Attempt: first}, nil
		})
	}, "second request did not wait for the first")
	firstErr := finish()

	require.NoError(t, firstErr)
	require.NoError(t, <-secondDone)
	assert.Equal(t, []registration.Attempt{first}, seen)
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

// saveRegistrationLink saves a live registration link to email and returns
// its secret and hash.
func saveRegistrationLink(t *testing.T, conn *pgx.Conn, email string) (string, [sha256.Size]byte) {
	t.Helper()

	secret, hash := randomsecret.New()
	_, err := conn.Exec(t.Context(), "INSERT INTO registration_links (token_hash, email, created_at, expires_at) VALUES ($1, $2, $3, $4)",
		hash[:], email, requestNow, requestNow.Add(24*time.Hour))
	require.NoError(t, err)
	return secret.Reveal(), hash
}

func TestRegistrationCompleteRollsBack(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	_, hash := saveRegistrationLink(t, conn, "visitor@example.org")
	refused := errors.New("refused")

	_, err := db.CompleteRegistration(t.Context(), hash, "visitor@example.org", func(registration.CompleteState) (registration.CompleteChange, error) {
		return registration.CompleteChange{}, refused
	})

	require.ErrorIs(t, err, refused)
	var users int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM users").Scan(&users))
	assert.Zero(t, users)
	assert.Len(t, registrationLinkHashes(t, conn), 1)
	assert.Empty(t, auditEvents(t, conn))
}

// holdCompletion starts [DB.CompleteRegistration] for hash and email, waits
// until its callback runs, and returns a function that lets the callback
// accept and waits for the result.
func holdCompletion(t *testing.T, db *DB, hash [sha256.Size]byte, email string) func() error {
	t.Helper()

	return postgrestest.HoldInCallback(t, db.pool, func(pause func() error) error {
		_, err := db.CompleteRegistration(t.Context(), hash, email, func(registration.CompleteState) (registration.CompleteChange, error) {
			return registration.CompleteChange{PasswordHash: passwordhash.From("unused"), At: requestNow}, pause()
		})
		return err
	})
}

// A second submission waits for the first, then sees its account beside the
// kept link.
func TestRegistrationCompleteSerializes(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	_, hash := saveRegistrationLink(t, conn, "visitor@example.org")

	finish := holdCompletion(t, db, hash, "visitor@example.org")
	var state registration.CompleteState
	secondDone := postgrestest.Blocked(t, db.pool, func() error {
		_, err := db.CompleteRegistration(t.Context(), hash, "visitor@example.org", func(seen registration.CompleteState) (registration.CompleteChange, error) {
			state = seen
			return registration.CompleteChange{}, registration.ErrAccountExists
		})
		return err
	}, "the second completion did not wait for the first")

	require.NoError(t, finish())
	require.ErrorIs(t, <-secondDone, registration.ErrAccountExists)
	assert.NotNil(t, state.Link)
	assert.True(t, state.AccountExists)
}

// The cleanup deletes links expiring at or before the cutoff, at most limit
// at a time, and leaves a link another transaction holds for a later call.
func TestRegistrationCleanup(t *testing.T) {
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
