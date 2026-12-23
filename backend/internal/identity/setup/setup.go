// Package setup creates an instance's first administrator with the setup
// token the operator configured.
package setup

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/sensitive"
)

// Status describes whether the first administrator can be created.
type Status string

// The setup statuses: unconfigured without a setup token, open with one,
// and done once an administrator exists.
const (
	StatusUnconfigured Status = "unconfigured"
	StatusOpen         Status = "open"
	StatusDone         Status = "done"
)

// Setup errors identify expected failures without including credentials.
var (
	ErrDone         = errors.New("setup is done")
	ErrUnconfigured = errors.New("setup is unconfigured")
	ErrTokenInvalid = errors.New("setup token is invalid")
)

// Input carries the token and credentials for [Service.Setup], and the
// device the first administrator signs in from.
type Input struct {
	Token    sensitive.Text
	Email    string
	Password sensitive.Text
	Device   session.Device
}

// Admin is the normalized email and password hash to save, and when
// the administrator is created.
type Admin struct {
	Email        string
	PasswordHash passwordhash.Hash
	CreatedAt    time.Time
}

// State is the saved state needed to decide whether setup is done.
type State struct {
	AdminExists bool
}

// Service holds the first administrator's setup rules.
type Service struct {
	storage  Storage
	sessions *session.Service
	budget   *passwordhash.Budget
	token    sensitive.Text // zero: no setup token configured
	now      func() time.Time
}

// New returns a [Service] that saves through storage, counts attempts and
// signs the first administrator in with sessions, takes the memory to hash
// the password from budget, and dates what it saves by now.
// token is empty, or one whose length was checked at startup.
func New(storage Storage, sessions *session.Service, budget *passwordhash.Budget, token sensitive.Text, now func() time.Time) *Service {
	return &Service{storage: storage, sessions: sessions, budget: budget, token: token, now: now}
}

// Status returns [StatusDone] once an administrator exists, even after the
// token is removed, and otherwise [StatusUnconfigured] without a setup
// token or [StatusOpen] with one. It returns storage's error.
func (s *Service) Status(ctx context.Context) (Status, error) {
	state, err := s.storage.ReadSetup(ctx)
	if err != nil {
		return "", err
	}
	if state.AdminExists {
		return StatusDone, nil
	}
	if s.token.IsZero() {
		return StatusUnconfigured, nil
	}
	return StatusOpen, nil
}

// Setup creates the first administrator and signs them in from
// input.Device. It returns the administrator and their session. It returns
// the error of [session.Service.ReserveSetupAttempt] over the limit,
// [emailaddress.ErrInvalid] for an invalid email,
// [account.ErrPasswordInvalid] for a password that breaks the rule, and
// [ErrDone], [ErrUnconfigured], or [ErrTokenInvalid] when setup is not
// open to input's token.
func (s *Service) Setup(ctx context.Context, input Input) (account.User, session.SignedIn, error) {
	// 1. Refuse an invalid email or password before anything is stored:
	// input alone decides it, so it reserves no attempt.
	email, err := emailaddress.Parse(input.Email)
	if err != nil {
		return account.User{}, session.SignedIn{}, err
	}
	if err := account.ValidatePassword(input.Password); err != nil {
		return account.User{}, session.SignedIn{}, err
	}

	// 2. Reserve an attempt from the client's address. A refusal below keeps
	// it, so a failed attempt counts.
	attempt, err := s.sessions.ReserveSetupAttempt(ctx, input.Device.Addr)
	if err != nil {
		return account.User{}, session.SignedIn{}, err
	}

	// 3. Claim setup, then give the attempt back: only a claim that
	// succeeds stops counting against the address.
	user, err := s.claim(ctx, email, input)
	if err != nil {
		return account.User{}, session.SignedIn{}, err
	}
	if err := s.sessions.ClearAttempt(ctx, attempt); err != nil {
		return account.User{}, session.SignedIn{}, err
	}

	// If this fails, the administrator stays saved and signs in as usual.
	signedIn, err := s.sessions.SignInFirstAdmin(ctx, user.ID, input.Device)
	if err != nil {
		return account.User{}, session.SignedIn{}, err
	}
	return user, signedIn, nil
}

// claim saves the administrator with email and input's password when
// setup is open to input's token. It returns the administrator, or
// [ErrDone], [ErrUnconfigured], or [ErrTokenInvalid].
func (s *Service) claim(ctx context.Context, email string, input Input) (account.User, error) {
	// 1. Refuse when setup is done or not configured, before the token, so
	// either answers the same to any token.
	status, err := s.Status(ctx)
	if err != nil {
		return account.User{}, err
	}
	switch status {
	case StatusDone:
		return account.User{}, ErrDone
	case StatusUnconfigured:
		return account.User{}, ErrUnconfigured
	}

	// 2. Compare the token before the password hash, as configured,
	// whitespace included. Equal-size digests compared in constant time
	// reveal neither the configured token's length nor how much of it
	// matched.
	given := sha256.Sum256([]byte(input.Token.Reveal()))
	configured := sha256.Sum256([]byte(s.token.Reveal()))
	if subtle.ConstantTimeCompare(given[:], configured[:]) != 1 {
		return account.User{}, ErrTokenInvalid
	}

	// 3. Hash the password: Argon2id must finish before storage takes the
	// table lock.
	passwordHash, err := passwordhash.New(ctx, s.budget, input.Password)
	if err != nil {
		return account.User{}, err
	}

	// 4. Under the lock, insert the administrator unless one exists, so
	// concurrent claims cannot create a second one.
	admin := Admin{Email: email, PasswordHash: passwordHash}
	return s.storage.UpdateSetup(ctx, func(state State) (Admin, error) {
		if state.AdminExists {
			return Admin{}, ErrDone
		}
		admin.CreatedAt = s.now()
		return admin, nil
	})
}
