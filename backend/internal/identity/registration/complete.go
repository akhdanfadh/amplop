package registration

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

var (
	// ErrLinkInvalid means a registration link is malformed, unknown, or
	// expired.
	ErrLinkInvalid = errors.New("registration link is not valid")
	// ErrAccountExists means the link's email has an account, e.g. one an
	// earlier submission of the same link created.
	ErrAccountExists = errors.New("email already has an account")
	// ErrEmailMismatch means a live registration link was sent to another
	// email than the one given with it.
	ErrEmailMismatch = errors.New("registration link was sent to another email")
)

// CompleteState is what [Storage.ReadCompletion] and
// [Storage.CompleteRegistration] read for one registration link.
type CompleteState struct {
	Open          bool  // an administrator has registration open
	Link          *Link // nil: no link has the secret's hash
	AccountExists bool  // an account has the email asked about; false when Link is nil
}

// CompleteInput is the secret of a registration link, the email typed with
// it, and the password of the member to create.
type CompleteInput struct {
	Secret   sensitive.Text
	Email    string
	Password sensitive.Text
}

// CompleteChange is the password of the member to create, and when they
// register.
type CompleteChange struct {
	PasswordHash passwordhash.Hash
	// At is when the member registers: their email is verified then, which
	// the link proves, they join then, and the audit event records it.
	At time.Time
}

// Complete creates a member with input's password and a verified email,
// the one the registration link with input's secret was sent to, when
// input's email is that one, and returns the member. It creates no
// session. It returns [account.ErrPasswordInvalid] for a password outside
// the length rule, [emailaddress.ErrInvalid] for an invalid email,
// [ErrClosed] while amplop is under maintenance or when an administrator has
// closed registration, [ErrAccountExists] when the link's email already has
// an account, [ErrLinkInvalid] for a link that is malformed, unknown, or
// expired, [ErrEmailMismatch] for a live link sent to another email, and the
// context's error if it ends while waiting to hash.
//
// DESIGN: Complete has no throttle. The secret has 256 random bits, so guessing
// one is hopeless however fast the guesses come. Guesses are refused before
// the Argon2id hash, and the one budget identity's features hash from bounds
// the hashes in progress, so one live link sent many times at once cannot
// exhaust memory.
//
// DESIGN: input's email must be the link's, so a link someone sends for an
// address they control cannot create that account for a person who types
// their own (link fixation).
func (s *Service) Complete(ctx context.Context, input CompleteInput) (account.User, error) {
	// 1. Refuse what needs no storage: a bad password, an invalid email, or
	// a malformed secret.
	if err := account.ValidatePassword(input.Password); err != nil {
		return account.User{}, err
	}
	email, err := emailaddress.Parse(input.Email)
	if err != nil {
		return account.User{}, err
	}
	hash, err := randomsecret.Hash(input.Secret)
	if err != nil {
		return account.User{}, ErrLinkInvalid
	}

	// 2. Refuse while amplop is under maintenance, before the link is read. A
	// restore deletes every link, so "closed" tells the visitor more than "ask
	// for a new one", which would then be refused.
	active, err := s.maintenance.Active(ctx)
	if err != nil {
		return account.User{}, err
	}
	if active {
		return account.User{}, ErrClosed
	}

	// 3. Check the link without a lock, so a guessed secret costs no hash.
	state, err := s.storage.ReadCompletion(ctx, hash, email)
	if err != nil {
		return account.User{}, err
	}
	if err := checkCompletion(state, email, s.now()); err != nil {
		return account.User{}, err
	}

	// 4. Hash before storage takes its lock: Argon2id is slow.
	passwordHash, err := passwordhash.New(ctx, s.budget, input.Password)
	if err != nil {
		return account.User{}, err
	}
	return s.storage.CompleteRegistration(ctx, hash, email, func(state CompleteState) (CompleteChange, error) {
		// 5. Check again under the lock: anything may have changed during
		// the hash.
		now := s.now()
		if err := checkCompletion(state, email, now); err != nil {
			return CompleteChange{}, err
		}
		return CompleteChange{PasswordHash: passwordHash, At: now}, nil
	})
}

// checkCompletion returns why state cannot create a member at now for email,
// or nil.
func checkCompletion(state CompleteState, email string, now time.Time) error {
	// A pause holds back only links not yet sent, so it does not stop a link
	// that arrived. Closing deletes every link, so a closed registration has
	// none left; this comes first to say why.
	if !state.Open {
		return ErrClosed
	}
	if state.Link == nil || !state.Link.ExpiresAt.After(now) {
		return ErrLinkInvalid
	}
	// The link saved an exact copy of the email, which is already in
	// emailaddress.Parse's form, so any difference is another address.
	if email != state.Link.Email {
		return ErrEmailMismatch
	}
	// Links stay until they expire, so a link sent again after it made its
	// account, or another link to the same email, finds that account. This
	// comes after the email check: a visitor holding a link to their own
	// address must not learn whether another email has an account.
	if state.AccountExists {
		return ErrAccountExists
	}
	return nil
}
