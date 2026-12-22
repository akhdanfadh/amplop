package identitystore

import (
	"errors"
	"fmt"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres"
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

func TestAttemptsParallel(t *testing.T) {
	cases := []struct {
		name              string
		requests, allowed int
		email             func(int) string
	}{
		{"pair", 16, 5, func(int) string { return "Admin@example.com" }},
		{"address", 64, 50, func(i int) string { return fmt.Sprintf("user%d@example.com", i) }},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			db, conn := setupStorage(t)
			pool, err := postgres.Open(t.Context(), databaseSettings(conn.Config().ConnString()), "amplop test")
			require.NoError(t, err)
			t.Cleanup(pool.Close)
			other := New(pool, nil)
			now := time.Date(2026, time.October, 28, 12, 0, 0, 0, time.UTC)
			clock := func() time.Time { return now }
			limiters := []*session.Throttle{session.NewThrottle(db, clock), session.NewThrottle(other, clock)}
			start := make(chan struct{})
			errs := make(chan error, c.requests)
			var group sync.WaitGroup
			for i := range c.requests {
				group.Go(func() {
					<-start
					_, err := limiters[i%len(limiters)].Begin(t.Context(), c.email(i), netip.MustParseAddr("192.0.2.1"))
					errs <- err
				})
			}
			close(start)
			waitFor(t, &group, "a sign-in attempt did not finish")
			close(errs)
			var allowed, blocked int
			for err := range errs {
				if errors.Is(err, session.ErrThrottled) {
					blocked++
					continue
				}
				require.NoError(t, err)
				allowed++
			}
			assert.Equal(t, c.allowed, allowed)
			assert.Equal(t, c.requests-c.allowed, blocked)
			var count int
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_attempts").Scan(&count))
			assert.Equal(t, c.allowed, count)
		})
	}
}

func TestAttemptsSuccessAndExpiry(t *testing.T) {
	db, conn := setupStorage(t)
	now := time.Date(2026, time.October, 28, 12, 0, 0, 0, time.UTC)
	limiter := session.NewThrottle(db, func() time.Time { return now })
	addr := netip.MustParseAddr("192.0.2.1")
	id, err := limiter.Begin(t.Context(), "Admin@example.com", addr)
	require.NoError(t, err)
	_, err = limiter.BeginSetup(t.Context(), addr)
	require.NoError(t, err)
	require.NoError(t, limiter.Succeed(t.Context(), id))
	require.NoError(t, limiter.Succeed(t.Context(), id))
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_attempts").Scan(&count))
	assert.Equal(t, 1, count)

	now = now.Add(15 * time.Minute)
	_, err = limiter.Begin(t.Context(), "a@example.com", netip.MustParseAddr("192.0.2.2"))
	require.NoError(t, err)
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_attempts").Scan(&count))
	assert.Equal(t, 1, count, "old rows from other addresses must be removed too")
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
