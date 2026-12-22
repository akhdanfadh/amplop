package session

import (
	"crypto/sha256"
	"errors"
	"time"

	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

const (
	// Product policy: limit the time and guesses allowed after password proof.
	challengeLifetime     = 5 * time.Minute
	challengeFailureLimit = 5
)

// ErrInvalidChallenge requires password sign-in again, without revealing why.
var ErrInvalidChallenge = errors.New("invalid sign-in challenge")

// Challenge is pending second-factor proof, never an authenticated session.
// [Storage] receives the hash; only the browser receives the secret.
type Challenge struct {
	TokenHash [sha256.Size]byte
	UserID    memberid.ID
	ExpiresAt time.Time
	Failures  int
}

func newChallenge(userID memberid.ID, now func() time.Time) (sensitive.Text, Challenge) {
	secret, hash := randomsecret.New()
	return secret, Challenge{
		TokenHash: hash,
		UserID:    userID,
		ExpiresAt: now().UTC().Add(challengeLifetime),
	}
}

// checkChallenge returns [ErrInvalidChallenge] for a challenge that has
// expired at now, and nil for one still in time.
func checkChallenge(state Challenge, now func() time.Time) error {
	if !now().Before(state.ExpiresAt) {
		return ErrInvalidChallenge
	}
	return nil
}
