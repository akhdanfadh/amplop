// Package session signs people in and keeps their browser sessions.
package session

import (
	"crypto/sha256"
	"errors"
	"log/slog"
	"time"
	"uuid"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

const (
	idleTimeout = 7 * 24 * time.Hour
	maxLifetime = 30 * 24 * time.Hour

	// MaxSessions is the most live sessions a member keeps. A sign-in beyond
	// that ends the one used longest ago, by its saved last use. It bounds
	// what one holder of a password can save: only the kit's limit on
	// requests slows a sign-in that succeeds, so without a cap one client
	// could keep hundreds of thousands alive, and the session list reads them
	// all. Product policy: ten sign-ins a day from private windows, each
	// alive for idleTimeout, are 70 at a time.
	//
	// DESIGN: No sign-in is refused for it: whoever holds the password could
	// then fill the number and keep the member out. Ending a session gives
	// them nothing new: they can already end all the others, with End Other
	// Sessions or, on an administrator's account without two-factor
	// authentication, by finishing its setup.
	MaxSessions = 100

	// TouchInterval is how old a session's saved last use must be before a
	// check writes it again. A check before that reads only, which saves a
	// write on most requests; every check still reads the session and its
	// account.
	TouchInterval = time.Hour

	// EnrollmentSessionLifetime is the fixed lifetime of a session with
	// enrollment access. Product policy: enough to set up two-factor
	// authentication, matching the enrollment's own limit; a forgotten one
	// ends soon.
	EnrollmentSessionLifetime = 15 * time.Minute
)

var errExpired = errors.New("session is expired")

// Service holds the rules of signing in and of browser sessions.
type Service struct {
	storage  Storage
	accounts *account.Service
	verifier *totp.Verifier
	now      func() time.Time
	logger   *slog.Logger

	guessWarnings guessWarnings
}

// New returns a [Service] that keeps sessions, sign-in challenges, and
// sign-in attempts in storage, checks passwords with accounts and sign-in
// codes with verifier, dates what it saves by now, and logs to logger an
// attempt it could not give back, an account many clients guess at, and the
// sessions a sign-in ended at the cap.
func New(storage Storage, accounts *account.Service, verifier *totp.Verifier, now func() time.Time, logger *slog.Logger) *Service {
	return &Service{
		storage: storage, accounts: accounts, verifier: verifier, now: now, logger: logger,
		guessWarnings: guessWarnings{warned: map[memberid.ID]time.Time{}},
	}
}

// State is the session data saved by storage, without the cookie secret.
// ID is the public identifier storage assigns; it is the nil UUID before insert.
// It names no member: storage saves it for the one its method is called with.
type State struct {
	TokenHash  [sha256.Size]byte
	ID         uuid.UUID
	CreatedAt  time.Time
	LastUsedAt time.Time
	ExpiresAt  time.Time
	Device     Device
}

// issued is a new session's cookie secret and the state to save.
type issued struct {
	secret sensitive.Text
	state  State
}

// newSession creates a fresh secret that lives at most lifetime, normally
// [maxLifetime]. It keeps the device details of the request that creates
// the session.
func newSession(device Device, lifetime time.Duration, now func() time.Time) issued {
	secret, hash := randomsecret.New()
	createdAt := now()
	return issued{
		secret: secret,
		state: State{
			TokenHash:  hash,
			CreatedAt:  createdAt,
			LastUsedAt: createdAt,
			ExpiresAt:  createdAt.Add(lifetime),
			Device:     cleanDevice(device),
		},
	}
}

// Expiry is the expiry rule at one moment, as two limits storage can
// compare in SQL: a session is expired when ExpiresAt is at or before
// ExpiresBy, or LastUsedAt is at or before LastUsedBy.
type Expiry struct {
	ExpiresBy  time.Time
	LastUsedBy time.Time
}

func expiryAt(now time.Time) Expiry {
	return Expiry{ExpiresBy: now, LastUsedBy: now.Add(-idleTimeout)}
}

func (e Expiry) expired(state State) bool {
	return !state.ExpiresAt.After(e.ExpiresBy) || !state.LastUsedAt.After(e.LastUsedBy)
}

// checkSession rejects expired state before any last-use update.
func checkSession(state State, now func() time.Time) (State, error) {
	checkedAt := now()
	if expiryAt(checkedAt).expired(state) {
		return State{}, errExpired
	}

	if checkedAt.Sub(state.LastUsedAt) >= TouchInterval {
		state.LastUsedAt = checkedAt
	}
	return state, nil
}
