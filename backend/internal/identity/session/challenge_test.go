package session

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/randomsecret"
)

func TestNewChallenge(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, time.October, 29, 12, 0, 0, 0, time.FixedZone("test", 7*60*60))}

	secret, state := newChallenge(clock.Now)

	raw, err := base64.RawURLEncoding.Strict().DecodeString(secret.Reveal())
	require.NoError(t, err)
	assert.Len(t, raw, 32)
	hash, err := randomsecret.Hash(secret)
	require.NoError(t, err)
	assert.Equal(t, hash, state.TokenHash)
	assert.Zero(t, state.Failures)
	assert.WithinDuration(t, clock.Now().Add(5*time.Minute), state.ExpiresAt, 0)
}

func TestChallengeSecrets(t *testing.T) {
	clock := &fakeClock{now: time.Date(2026, time.October, 29, 12, 0, 0, 0, time.UTC)}

	firstSecret, first := newChallenge(clock.Now)
	secondSecret, second := newChallenge(clock.Now)

	assert.NotEqual(t, firstSecret.Reveal(), secondSecret.Reveal())
	assert.NotEqual(t, first.TokenHash, second.TokenHash)
}

func TestChallengeExpiry(t *testing.T) {
	for _, c := range []struct {
		name string
		age  time.Duration
		want error
	}{
		{"before expiry", 5*time.Minute - time.Nanosecond, nil},
		{"at expiry", 5 * time.Minute, ErrInvalidChallenge},
		{"after expiry", 5*time.Minute + time.Nanosecond, ErrInvalidChallenge},
	} {
		t.Run(c.name, func(t *testing.T) {
			clock := &fakeClock{now: time.Date(2026, time.October, 29, 12, 0, 0, 0, time.UTC)}
			_, state := newChallenge(clock.Now)
			clock.Advance(c.age)

			err := checkChallenge(state, clock.Now)

			require.ErrorIs(t, err, c.want)
		})
	}
}
