package identitystore

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// Of 16 reservations one client sends at once, whose check allows five,
// five are saved: each waits for the one before it, the client's first
// included, and counts what that one saved.
func TestReserveAttemptParallel(t *testing.T) {
	// Given a first reservation held in its check.
	const requests, allowed = 16, 5
	db, conn := setupStorage(t)
	full := errors.New("five attempts are enough")
	check := func(earlier []time.Time) error {
		if len(earlier) >= allowed {
			return full
		}
		return nil
	}
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		return reserveSignIn(t, db, "192.0.2.1/32", fixtureTime, func(earlier []time.Time) error {
			if err := pause(); err != nil {
				return err
			}
			return check(earlier)
		})
	})

	// When the others are sent.
	reserve := func() error {
		return reserveSignIn(t, db, "192.0.2.1/32", fixtureTime, check)
	}
	second := postgrestest.Blocked(t, conn, reserve, "the second reservation did not wait for the first")
	rest := make(chan error, requests-2)
	for range requests - 2 {
		go func() { rest <- reserve() }()
	}
	require.NoError(t, finish())
	results := []error{postgrestest.Receive(t, second, "the second reservation did not end")}
	for range requests - 2 {
		results = append(results, postgrestest.Receive(t, rest, "a reservation did not end"))
	}

	// Then five are saved, the first among them.
	saved := 1
	for _, err := range results {
		if errors.Is(err, full) {
			continue
		}
		require.NoError(t, err)
		saved++
	}
	assert.Equal(t, allowed, saved)
	assert.Equal(t, allowed, countSignIns(t, conn))
}

// A reservation counts only its client's attempts that are still in the
// window; older ones stay for the cleanup.
func TestReserveAttemptWindow(t *testing.T) {
	// Given two attempts of one client, one that has just left the window
	// and one a second newer, and another client's.
	db, conn := setupStorage(t)
	left := fixtureTime.Add(-signInWindow)
	newer := left.Add(time.Second)
	saveSignInAttempt(t, conn, nil, "192.0.2.1/32", left)
	saveSignInAttempt(t, conn, nil, "192.0.2.1/32", newer)
	saveSignInAttempt(t, conn, nil, "192.0.2.2/32", newer)

	// When the client's next is reserved.
	var seen []time.Time
	err := reserveSignIn(t, db, "192.0.2.1/32", fixtureTime, func(earlier []time.Time) error {
		seen = earlier
		return nil
	})

	// Then it counted the client's newer one alone, and deleted none.
	require.NoError(t, err)
	assert.Equal(t, []time.Time{newer}, seen)
	assert.Equal(t, 4, countSignIns(t, conn))
}

// A count of the clients guessing at one email that cannot read the account
// says so, so the one line that logs it names what failed. It reads the
// account whatever it counted, or an answer's time would tell whether others
// guess at that email.
func TestReadGuessingFails(t *testing.T) {
	// Given a new database, so the email has no account and no attempts, that
	// has lost the accounts.
	db, conn := setupStorage(t)
	_, err := conn.Exec(t.Context(), "ALTER TABLE users RENAME TO users_gone")
	require.NoError(t, err)

	// When the guesses at an email are read.
	_, err = db.ReadGuessing(t.Context(), "kate@example.org", fixtureTime, 1)

	// Then the error names the read.
	require.ErrorContains(t, err, "read user ID: ")
}
