package identitystore

import (
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
)

// Of 16 reservations one client sends at once, whose check allows five,
// five are saved: each waits for the one before it, the client's first
// included, and counts what that one saved.
func TestReserveAttemptParallel(t *testing.T) {
	// Given a first reservation held in its check.
	const requests, allowed = 16, 5
	db, conn := setupStorage(t)
	attempt := session.Attempt{ClientPrefix: "192.0.2.1/32", CreatedAt: fixtureTime}
	since := fixtureTime.Add(-15 * time.Minute)
	full := errors.New("five attempts are enough")
	check := func(rows []session.Attempt) error {
		if len(rows) >= allowed {
			return full
		}
		return nil
	}
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		_, err := db.ReserveAttempt(t.Context(), attempt, since, func(rows []session.Attempt) error {
			if err := pause(); err != nil {
				return err
			}
			return check(rows)
		})
		return err
	})

	// When the others are sent.
	reserve := func() error {
		_, err := db.ReserveAttempt(t.Context(), attempt, since, check)
		return err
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
	var rows int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_attempts").Scan(&rows))
	assert.Equal(t, allowed, rows)
}

// Check sees the address's earlier live attempts; rejecting saves nothing and
// rolls back the cleanup.
func TestAttemptsRollback(t *testing.T) {
	db, conn := setupStorage(t)
	now := time.Date(2026, time.October, 28, 12, 0, 0, 0, time.UTC)
	for _, at := range []time.Time{now.Add(-time.Hour), now.Add(-time.Minute)} {
		_, err := conn.Exec(t.Context(), "INSERT INTO sign_in_attempts (client_prefix, created_at) VALUES ($1, $2)", "192.0.2.1", at)
		require.NoError(t, err)
	}
	attempt := session.Attempt{ClientPrefix: "192.0.2.1", CreatedAt: now}
	rejected := errors.New("reservation rejected")

	id, err := db.ReserveAttempt(t.Context(), attempt, now.Add(-15*time.Minute), func(rows []session.Attempt) error {
		require.Len(t, rows, 1, "check sees only earlier attempts inside the window")
		assert.Equal(t, now.Add(-time.Minute), rows[0].CreatedAt)
		return rejected
	})

	require.ErrorIs(t, err, rejected)
	assert.Zero(t, id)
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_attempts").Scan(&count))
	assert.Equal(t, 2, count, "rejection saves nothing and rolls back the cleanup")
}
