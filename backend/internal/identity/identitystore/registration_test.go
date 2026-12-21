package identitystore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"maps"
	"net/netip"
	"net/url"
	"slices"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/registration"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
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

func TestRegistrationStorage(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	service := registration.NewService(db, func() time.Time { return requestNow })

	// A new installation starts closed, without system email.
	settings, err := service.Settings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, registration.Settings{Status: registration.StatusClosed, AllowedActions: []registration.Action{registration.ActionClose}}, settings)

	// Neither missing nor untested settings can open it.
	_, err = service.Save(t.Context(), admin, registration.StateOpen)
	require.ErrorIs(t, err, registration.ErrSystemEmailNotTested)
	saveSystemEmail(t, conn, untested)
	_, err = service.Save(t.Context(), admin, registration.StateOpen)
	require.ErrorIs(t, err, registration.ErrSystemEmailNotTested)

	// Tested settings can.
	saveSystemEmail(t, conn, tested)
	saved, err := service.Save(t.Context(), admin, registration.StateOpen)
	require.NoError(t, err)
	assert.Equal(t, registration.Settings{
		Status: registration.StatusOpen, SystemEmailTested: true, AllowedActions: []registration.Action{registration.ActionOpen, registration.ActionClose},
	}, saved)

	// Settings that lose their test pause it.
	saveSystemEmail(t, conn, untested)
	settings, err = service.Settings(t.Context())
	require.NoError(t, err)
	assert.Equal(t, registration.Settings{Status: registration.StatusPaused, AllowedActions: []registration.Action{registration.ActionClose}}, settings)

	// Closing needs no tested settings.
	saved, err = service.Save(t.Context(), admin, registration.StateClosed)
	require.NoError(t, err)
	assert.Equal(t, registration.Settings{Status: registration.StatusClosed, AllowedActions: []registration.Action{registration.ActionClose}}, saved)

	// Each save is audited with its administrator and no account; the
	// refused ones are not.
	assert.Equal(t, []auditEvent{
		{Action: "registration-opened", Actor: &admin},
		{Action: "registration-closed", Actor: &admin},
	}, auditEvents(t, conn))
	assert.Equal(t, []time.Time{requestNow}, auditTimes(t, conn, "registration-opened"))
	assert.Equal(t, []time.Time{requestNow}, auditTimes(t, conn, "registration-closed"))
}

func TestRegistrationUpdateRollsBack(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	refused := errors.New("refused")

	err := db.UpdateRegistration(t.Context(), admin, func(registration.Record) (registration.StateChange, error) {
		return registration.StateChange{}, refused
	})

	require.ErrorIs(t, err, refused)
	record, err := db.ReadRegistration(t.Context())
	require.NoError(t, err)
	assert.Equal(t, registration.Record{State: registration.StateClosed}, record)
	assert.Empty(t, auditEvents(t, conn))
}

// An open that waits for a system email save sees the save's result: new
// settings have not passed a test, so registration stays closed.
func TestRegistrationOpenWaitsForSave(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	saveSystemEmail(t, conn, tested)

	// Given a system email save that has cleared the tested time but not
	// committed.
	save, err := conn.Begin(t.Context())
	require.NoError(t, err)
	defer save.Rollback(context.Background()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = save.Exec(t.Context(), "UPDATE system_email SET tested_at = NULL")
	require.NoError(t, err)

	// When an administrator opens registration meanwhile.
	opened := postgrestest.Blocked(t, db.pool, func() error {
		_, err := registration.NewService(db, microtime.Now).Save(t.Context(), admin, registration.StateOpen)
		return err
	}, "the open did not wait for the save")
	require.NoError(t, save.Commit(t.Context()))

	// Then the open is refused and nothing is recorded.
	require.ErrorIs(t, <-opened, registration.ErrSystemEmailNotTested)
	record, err := db.ReadRegistration(t.Context())
	require.NoError(t, err)
	assert.Equal(t, registration.Record{State: registration.StateClosed}, record)
	assert.Empty(t, auditEvents(t, conn))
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

func TestRegistrationRequestStorage(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	verificationUser(t, conn, "member@example.org")
	first := registration.Attempt{Email: "visitor@example.org", ClientPrefix: "192.0.2.1", Outcome: registration.OutcomeLink, CreatedAt: requestNow}
	link := registration.Link{TokenHash: sha256.Sum256([]byte("secret")), Email: "visitor@example.org", CreatedAt: requestNow, ExpiresAt: requestNow.Add(24 * time.Hour)}

	// A new email sees no account and no attempts, and saves its link.
	seen := requestRegistration(t, db, "visitor@example.org", registration.RequestChange{Attempt: first, Link: &link})
	assert.Equal(t, registration.RequestState{Registration: registration.Record{State: registration.StateOpen, SystemEmailTested: true}}, seen)

	// An email with an account says so, and sees the earlier attempt.
	notice := registration.Attempt{Email: "member@example.org", ClientPrefix: "2001:db8::1", Outcome: registration.OutcomeNotice, CreatedAt: requestNow}
	seen = requestRegistration(t, db, "member@example.org", registration.RequestChange{Attempt: notice})
	assert.True(t, seen.AccountExists)
	assert.Equal(t, []registration.Attempt{first}, seen.Attempts)

	seen = requestRegistration(t, db, "visitor@example.org", registration.RequestChange{Attempt: first})
	assert.False(t, seen.AccountExists)
	assert.ElementsMatch(t, []registration.Attempt{first, notice}, seen.Attempts)
	assert.Equal(t, map[string]string{hex.EncodeToString(link.TokenHash[:]): "visitor@example.org"}, registrationLinkHashes(t, conn))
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

// The service against PostgreSQL: an email gets three messages in an hour,
// links and notices alike, and later requests for it send nothing but are
// still answered and recorded.
func TestRegistrationRequests(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	verificationUser(t, conn, "member@example.org")
	mailer := &verificationMailer{}
	requests := registration.NewRequests(db, mailer, &url.URL{Scheme: "https", Host: "mail.example.com"}, func() time.Time { return requestNow }, discard)
	client := netip.MustParseAddr("192.0.2.1")

	for range 4 {
		require.NoError(t, requests.Send(t.Context(), "visitor@example.org", client))
		require.NoError(t, requests.Send(t.Context(), "member@example.org", client))
	}

	assert.Len(t, mailer.bodies, 6)
	assert.Len(t, registrationLinkHashes(t, conn), 3)
	rows, err := conn.Query(t.Context(), "SELECT outcome FROM registration_attempts ORDER BY id")
	require.NoError(t, err)
	outcomes, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{"link", "notice", "link", "notice", "link", "notice", "skipped", "skipped"}, outcomes)
}

// Closing deletes every attempt and link, so their emails and client
// addresses are not kept while registration stays closed. Opening keeps them.
func TestRegistrationCloseDeletesRequests(t *testing.T) {
	for _, c := range []struct {
		state registration.State
		rows  int
	}{
		{registration.StateClosed, 0},
		{registration.StateOpen, 1},
	} {
		t.Run(string(c.state), func(t *testing.T) {
			db, conn := setupStorage(t)
			admin := systemEmailAdmin(t, conn)
			_, err := conn.Exec(t.Context(), `INSERT INTO registration_links (token_hash, email, created_at, expires_at) VALUES ('\x01', 'a@example.org', $1, $2)`,
				requestNow, requestNow.Add(24*time.Hour))
			require.NoError(t, err)
			_, err = conn.Exec(t.Context(), `INSERT INTO registration_attempts (email, client_prefix, outcome, created_at) VALUES ('a@example.org', '192.0.2.1', 'link', $1)`, requestNow)
			require.NoError(t, err)

			err = db.UpdateRegistration(t.Context(), admin, func(registration.Record) (registration.StateChange, error) {
				return registration.StateChange{State: c.state, At: requestNow}, nil
			})
			require.NoError(t, err)

			var links, attempts int
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT (SELECT count(*) FROM registration_links), (SELECT count(*) FROM registration_attempts)").Scan(&links, &attempts))
			assert.Equal(t, []int{c.rows, c.rows}, []int{links, attempts})
		})
	}
}

// A close waits for a request in progress, then deletes what it saved, so no
// link outlives the close.
func TestRegistrationCloseWaitsForRequest(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	link := registration.Link{TokenHash: sha256.Sum256([]byte("secret")), Email: "a@example.org", CreatedAt: requestNow, ExpiresAt: requestNow.Add(24 * time.Hour)}
	attempt := registration.Attempt{Email: "a@example.org", ClientPrefix: "192.0.2.1", Outcome: registration.OutcomeLink, CreatedAt: requestNow}

	// Given a request holding the lock, about to save its link.
	finish := postgrestest.HoldInCallback(t, db.pool, func(pause func() error) error {
		return db.RequestRegistration(t.Context(), "a@example.org", requestNow.Add(-24*time.Hour), func(registration.RequestState) (registration.RequestChange, error) {
			return registration.RequestChange{Attempt: attempt, Link: &link}, pause()
		})
	})

	// When an administrator closes registration meanwhile.
	closed := postgrestest.Blocked(t, db.pool, func() error {
		return db.UpdateRegistration(t.Context(), admin, func(registration.Record) (registration.StateChange, error) {
			return registration.StateChange{State: registration.StateClosed, At: requestNow}, nil
		})
	}, "the close did not wait for the request")
	requestErr := finish()

	// Then the close deletes what the request saved.
	require.NoError(t, requestErr)
	require.NoError(t, <-closed)
	assert.Empty(t, registrationLinkHashes(t, conn))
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

func TestRegistrationComplete(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	first, firstHash := saveRegistrationLink(t, conn, "visitor@example.org")
	second, secondHash := saveRegistrationLink(t, conn, "visitor@example.org")
	_, other := saveRegistrationLink(t, conn, "other@example.org")
	completion := registration.NewCompletion(db, func() time.Time { return requestNow })
	const password = "correct horse battery"

	user, err := completion.Complete(t.Context(), first, "visitor@example.org", password)
	require.NoError(t, err)

	// The member's email is verified: following the link proved it. They
	// joined then.
	assert.Equal(t, account.User{ID: user.ID, Email: "visitor@example.org", Role: account.RoleMember}, user)
	var role, passwordHash string
	var verifiedAt, createdAt time.Time
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT role, email_verified_at, password_hash, created_at FROM users WHERE id = $1", user.ID.Int64()).
		Scan(&role, &verifiedAt, &passwordHash, &createdAt))
	assert.Equal(t, "member", role)
	assert.Equal(t, requestNow, verifiedAt.UTC())
	assert.Equal(t, requestNow, createdAt.UTC())
	ok, err := passwordhash.From(passwordHash).Verify(t.Context(), sensitive.NewText(password))
	require.NoError(t, err)
	assert.True(t, ok, "the saved hash is of the password")

	// Every link stays until it expires.
	assert.Equal(t, map[string]string{
		hex.EncodeToString(firstHash[:]):  "visitor@example.org",
		hex.EncodeToString(secondHash[:]): "visitor@example.org",
		hex.EncodeToString(other[:]):      "other@example.org",
	}, registrationLinkHashes(t, conn))
	assert.Equal(t, []auditEvent{{Action: "member-registered", Target: new(user.ID.Int64())}}, auditEvents(t, conn))
	assert.Equal(t, []time.Time{requestNow}, auditTimes(t, conn, "member-registered"))

	// So the email's other link finds the account.
	_, err = completion.Complete(t.Context(), second, "visitor@example.org", password)
	require.ErrorIs(t, err, registration.ErrAccountExists)
}

func TestRegistrationCompleteReads(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	verificationUser(t, conn, "member@example.org")
	_, hash := saveRegistrationLink(t, conn, "member@example.org")
	open := registration.Record{State: registration.StateOpen, SystemEmailTested: true}
	want := registration.CompleteState{
		Registration:  open,
		Link:          &registration.Link{TokenHash: hash, Email: "member@example.org", CreatedAt: requestNow, ExpiresAt: requestNow.Add(24 * time.Hour)},
		AccountExists: true,
	}
	refused := errors.New("refused")
	var locked registration.CompleteState
	lockedRead := func(hash [sha256.Size]byte, email string) registration.CompleteState {
		_, err := db.CompleteRegistration(t.Context(), hash, email, func(state registration.CompleteState) (registration.CompleteChange, error) {
			locked = state
			return registration.CompleteChange{}, refused
		})
		require.ErrorIs(t, err, refused)
		return locked
	}

	// Both reads see the link and the account.
	state, err := db.ReadCompletion(t.Context(), hash)
	require.NoError(t, err)
	assert.Equal(t, want, state)
	assert.Equal(t, want, lockedRead(hash, "member@example.org"))

	// An unknown hash has no link; the locked read still checks the email.
	unknown := sha256.Sum256([]byte("unknown"))
	state, err = db.ReadCompletion(t.Context(), unknown)
	require.NoError(t, err)
	assert.Equal(t, registration.CompleteState{Registration: open}, state)
	assert.Equal(t, registration.CompleteState{Registration: open, AccountExists: true}, lockedRead(unknown, "member@example.org"))
}

// The member gets the link's email, whatever email the caller passed, and a
// create that accepts a missing link saves nothing.
func TestRegistrationCompleteLinkEmail(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	_, hash := saveRegistrationLink(t, conn, "visitor@example.org")
	accept := func(registration.CompleteState) (registration.CompleteChange, error) {
		return registration.CompleteChange{PasswordHash: "unused", At: requestNow}, nil
	}

	_, err := db.CompleteRegistration(t.Context(), sha256.Sum256([]byte("unknown")), "visitor@example.org", accept)
	require.ErrorIs(t, err, errNoLink)
	user, err := db.CompleteRegistration(t.Context(), hash, "other@example.org", accept)
	require.NoError(t, err)

	assert.Equal(t, "visitor@example.org", user.Email)
	assert.Len(t, registrationLinkHashes(t, conn), 1)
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
			return registration.CompleteChange{PasswordHash: "unused", At: requestNow}, pause()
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

// Setup waits for a completion in progress, so a setup and a completion for
// one email cannot both insert it.
func TestSetupWaitsForCompletion(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	_, hash := saveRegistrationLink(t, conn, "visitor@example.org")

	finish := holdCompletion(t, db, hash, "visitor@example.org")
	claimed := postgrestest.Blocked(t, db.pool, func() error {
		_, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
			return setup.Admin{Email: "admin@example.org", PasswordHash: passwordhash.From("unused"), CreatedAt: fixtureTime}, nil
		})
		return err
	}, "setup did not wait for the completion")

	require.NoError(t, finish())
	require.NoError(t, <-claimed)
}

// A close waits for a completion in progress, so no member is created after
// registration closed.
func TestRegistrationCloseWaitsForCompletion(t *testing.T) {
	db, conn := setupStorage(t)
	admin := systemEmailAdmin(t, conn)
	openRegistration(t, conn)
	_, hash := saveRegistrationLink(t, conn, "visitor@example.org")

	finish := holdCompletion(t, db, hash, "visitor@example.org")
	closed := postgrestest.Blocked(t, db.pool, func() error {
		return db.UpdateRegistration(t.Context(), admin, func(registration.Record) (registration.StateChange, error) {
			return registration.StateChange{State: registration.StateClosed, At: requestNow}, nil
		})
	}, "the close did not wait for the completion")

	require.NoError(t, finish())
	require.NoError(t, <-closed)
	var events []string
	for _, event := range auditEvents(t, conn) {
		events = append(events, event.Action)
	}
	assert.Equal(t, []string{"member-registered", "registration-closed"}, events)
}

// Clearing the system email's tested time waits for a completion in
// progress, so none completes while registration is paused.
func TestSystemEmailSaveWaitsForCompletion(t *testing.T) {
	db, conn := setupStorage(t)
	openRegistration(t, conn)
	_, hash := saveRegistrationLink(t, conn, "visitor@example.org")

	finish := holdCompletion(t, db, hash, "visitor@example.org")
	saved := postgrestest.Blocked(t, db.pool, func() error {
		_, err := db.pool.Exec(t.Context(), "UPDATE system_email SET tested_at = NULL")
		return err
	}, "the save did not wait for the completion")

	require.NoError(t, finish())
	require.NoError(t, <-saved)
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
	deleted, err := db.DeleteExpiredRegistrationLinks(t.Context(), requestNow, 10)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
	assert.ElementsMatch(t, []string{"04"}, slices.Collect(maps.Keys(registrationLinkHashes(t, conn))))
}
