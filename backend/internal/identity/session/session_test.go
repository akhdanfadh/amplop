package session

import (
	"encoding/base64"
	"net/netip"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/randomsecret"
)

type fakeClock struct{ now time.Time }

func (c *fakeClock) Now() time.Time { return c.now }

func (c *fakeClock) Advance(d time.Duration) { c.now = c.now.Add(d) }

func TestNewSession(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, time.October, 27, 12, 0, 0, 0, time.UTC)}

	issued := newSession(memberid.From(7), Device{}, maxLifetime, clock.Now)

	assert.Regexp(t, `^[A-Za-z0-9_-]{43}$`, issued.secret.Reveal())
	secret, err := base64.RawURLEncoding.Strict().DecodeString(issued.secret.Reveal())
	require.NoError(t, err)
	assert.Len(t, secret, 32)
	assert.Equal(t, memberid.From(7), issued.state.UserID)
	assert.Equal(t, uuid.Nil(), issued.state.ID, "storage assigns the public ID")
	assert.Equal(t, clock.now, issued.state.CreatedAt)
	assert.Equal(t, clock.now, issued.state.LastUsedAt)
	assert.Equal(t, time.Date(2026, time.November, 26, 12, 0, 0, 0, time.UTC), issued.state.ExpiresAt)
}

func TestNewSessionDevice(t *testing.T) {
	device := Device{UserAgent: "agent\xff", Addr: netip.MustParseAddr("::ffff:192.0.2.1")}

	issued := newSession(memberid.From(7), device, maxLifetime, microtime.Now)

	assert.Equal(t, Device{UserAgent: "agent", Addr: netip.MustParseAddr("192.0.2.1")}, issued.state.Device)
}

func TestNewSessionSecrets(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, time.October, 27, 12, 0, 0, 0, time.UTC)}

	first := newSession(memberid.From(7), Device{}, maxLifetime, clock.Now)
	second := newSession(memberid.From(7), Device{}, maxLifetime, clock.Now)
	hash, err := randomsecret.Hash(first.secret)
	require.NoError(t, err)

	assert.NotEqual(t, first.secret.Reveal(), second.secret.Reveal())
	assert.NotEqual(t, first.state.TokenHash, second.state.TokenHash)
	assert.Equal(t, first.state.TokenHash, hash)
}

func TestCheckSessionIdle(t *testing.T) {
	cases := []struct {
		name    string
		age     time.Duration
		expired bool
	}{
		{"before limit", 7*24*time.Hour - time.Nanosecond, false},
		{"at limit", 7 * 24 * time.Hour, true},
		{"after limit", 7*24*time.Hour + time.Nanosecond, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clock := &fakeClock{now: time.Date(2026, time.October, 27, 12, 0, 0, 0, time.UTC)}
			issued := newSession(memberid.From(7), Device{}, maxLifetime, clock.Now)
			clock.Advance(c.age)

			state, err := checkSession(issued.state, clock.Now)

			if c.expired {
				require.ErrorIs(t, err, errExpired)
				assert.Zero(t, state)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, issued.state.UserID, state.UserID)
			assert.Equal(t, issued.state.ExpiresAt, state.ExpiresAt)
		})
	}
}

func TestCheckSessionMax(t *testing.T) {
	cases := []struct {
		name    string
		age     time.Duration
		expired bool
	}{
		{"before limit", 30*24*time.Hour - time.Nanosecond, false},
		{"at limit", 30 * 24 * time.Hour, true},
		{"after limit", 30*24*time.Hour + time.Nanosecond, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clock := &fakeClock{now: time.Date(2026, time.October, 27, 12, 0, 0, 0, time.UTC)}
			issued := newSession(memberid.From(7), Device{}, maxLifetime, clock.Now)
			// Recent activity must not extend the fixed lifetime.
			issued.state.LastUsedAt = clock.now.Add(29 * 24 * time.Hour)
			clock.Advance(c.age)

			state, err := checkSession(issued.state, clock.Now)

			if c.expired {
				require.ErrorIs(t, err, errExpired)
				assert.Zero(t, state)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, issued.state.UserID, state.UserID)
			assert.Equal(t, issued.state.ExpiresAt, state.ExpiresAt)
		})
	}
}

func TestCheckSessionTouch(t *testing.T) {
	cases := []struct {
		name          string
		age, lastUsed time.Duration
	}{
		{"clock moved back", -time.Hour, 0},
		{"just used", 0, 0},
		{"before interval", time.Hour - time.Nanosecond, 0},
		{"at interval", time.Hour, time.Hour},
		{"after interval", time.Hour + time.Nanosecond, time.Hour + time.Nanosecond},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			clock := &fakeClock{now: time.Date(2026, time.October, 27, 12, 0, 0, 0, time.UTC)}
			issued := newSession(memberid.From(7), Device{}, maxLifetime, clock.Now)
			clock.Advance(c.age)

			state, err := checkSession(issued.state, clock.Now)
			require.NoError(t, err)

			want := issued.state
			want.LastUsedAt = want.LastUsedAt.Add(c.lastUsed)
			assert.Equal(t, want, state)
		})
	}
}

func TestCheckSessionActivity(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, time.October, 27, 12, 0, 0, 0, time.UTC)}
	issued := newSession(memberid.From(7), Device{}, maxLifetime, clock.Now)
	state := issued.state

	// Activity every six days keeps the idle deadline from being reached.
	for range 4 {
		clock.Advance(6 * 24 * time.Hour)
		updated, err := checkSession(state, clock.Now)
		require.NoError(t, err)

		assert.Equal(t, clock.now, updated.LastUsedAt)
		assert.Equal(t, issued.state.ExpiresAt, updated.ExpiresAt)
		state = updated
	}

	// Day 30 still expires the session despite the recent activity.
	clock.Advance(6 * 24 * time.Hour)
	_, err := checkSession(state, clock.Now)

	require.ErrorIs(t, err, errExpired)
}
