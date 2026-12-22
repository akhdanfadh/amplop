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
	"amplop/internal/util/encryption"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

const (
	idleTimeout = 7 * 24 * time.Hour
	maxLifetime = 30 * 24 * time.Hour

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
	storage      Storage
	accounts     *account.Service
	verifier     *totp.Verifier
	codeThrottle *totp.Throttle
	keys         *encryption.Keyring
	now          func() time.Time
	logger       *slog.Logger
}

// New returns a [Service] that keeps sessions, sign-in challenges and
// sign-in attempts in storage, checks passwords with accounts and sign-in
// codes with verifier, counts code attempts with codeThrottle, opens a
// factor's secret with keys, dates what it saves by now, and logs to
// logger an attempt it could not give back.
func New(storage Storage, accounts *account.Service, verifier *totp.Verifier, codeThrottle *totp.Throttle,
	keys *encryption.Keyring, now func() time.Time, logger *slog.Logger) *Service {
	return &Service{storage: storage, accounts: accounts, verifier: verifier, codeThrottle: codeThrottle, keys: keys, now: now, logger: logger}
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
	createdAt := now().UTC()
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
	now = now.UTC()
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
		state.LastUsedAt = checkedAt.UTC()
	}
	return state, nil
}
