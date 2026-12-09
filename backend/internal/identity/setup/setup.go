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

// Input carries the token and credentials for [Service.Setup].
type Input struct {
	Token    string
	Email    string
	Password string
}

// Admin is the normalized email and password hash to save, and when
// the administrator is created.
type Admin struct {
	Email        string
	PasswordHash string
	CreatedAt    time.Time
}

// State is the saved state needed to decide whether setup is done.
type State struct {
	AdminExists bool
}

// Storage keeps the first-admin claim.
type Storage interface {
	ReadSetup(ctx context.Context) (State, error)

	// UpdateSetup locks user writes, reads setup state, then calls update.
	// It saves the returned administrator only if update and the write succeed.
	UpdateSetup(ctx context.Context, update func(State) (Admin, error)) (account.User, error)
}

// Service holds the first administrator's setup rules. Only the setup
// token's digest is kept.
type Service struct {
	storage   Storage
	tokenHash *[sha256.Size]byte // nil: no setup token configured
	now       func() time.Time
}

// NewService uses an empty token or one whose length was checked at
// startup, and dates the first administrator by now.
func NewService(storage Storage, token string, now func() time.Time) *Service {
	service := &Service{storage: storage, now: now}
	if token != "" {
		digest := sha256.Sum256([]byte(token))
		service.tokenHash = &digest
	}
	return service
}

// Status reports done before checking whether the token is still configured.
func (s *Service) Status(ctx context.Context) (Status, error) {
	state, err := s.storage.ReadSetup(ctx)
	if err != nil {
		return "", err
	}
	if state.AdminExists {
		return StatusDone, nil
	}
	if s.tokenHash == nil {
		return StatusUnconfigured, nil
	}
	return StatusOpen, nil
}

// Setup claims the first administrator without creating a session and returns
// it. It returns [emailaddress.ErrInvalid] for an invalid email, and
// [ErrDone], [ErrUnconfigured], or [ErrTokenInvalid] when setup
// is not open to input's token.
func (s *Service) Setup(ctx context.Context, input Input) (account.User, error) {
	// 1. Refuse an invalid email.
	email, err := emailaddress.Parse(input.Email)
	if err != nil {
		return account.User{}, err
	}

	// 2. Refuse when setup is done or not configured.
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

	// 3. Compare the token before the password hash. Equal-size digests
	// avoid revealing the configured token's length.
	token := sha256.Sum256([]byte(input.Token))
	if subtle.ConstantTimeCompare(token[:], s.tokenHash[:]) != 1 {
		return account.User{}, ErrTokenInvalid
	}

	// 4. Hash the password: Argon2id must finish before storage takes the
	// table lock.
	passwordHash, err := passwordhash.New(ctx, sensitive.NewText(input.Password))
	if err != nil {
		return account.User{}, err
	}

	// 5. Under the lock, insert the administrator unless one exists.
	admin := Admin{Email: email, PasswordHash: passwordHash.Reveal()}
	return s.storage.UpdateSetup(ctx, func(state State) (Admin, error) {
		if state.AdminExists {
			return Admin{}, ErrDone
		}
		admin.CreatedAt = s.now().UTC()
		return admin, nil
	})
}
