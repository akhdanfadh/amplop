package passwordreset

import (
	"context"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// CompleteState is what [Storage.ReadPasswordReset] and
// [Storage.CompletePasswordReset] read for one reset link.
type CompleteState struct {
	Link        Link
	User        account.User // the link's user
	Deactivated bool         // the link's user is deactivated
}

// CompleteInput is the secret of a reset link, the email typed with it,
// and the new password.
type CompleteInput struct {
	Secret   sensitive.Text
	Email    string
	Password sensitive.Text
}

// CompleteChange is the new password's hash and when it changed.
type CompleteChange struct {
	PasswordHash passwordhash.Hash
	// The notice to the owner names it, so a reset they did not ask for
	// does not go unnoticed (OWASP's Forgot Password Cheat Sheet). The
	// audit event records it too. It also decides whether a two-factor setup
	// is still in progress.
	ChangedAt time.Time
}

// Complete sets input's password as the password of the user the reset link
// with input's secret was sent to, when input's email is that link's, and ends
// the password's expiry. It signs that user out everywhere, ends a two-factor
// setup still in progress and backup codes not saved yet, starts a stopped
// two-factor offer again, and returns the user. It signs no one in. With the
// reset it saves a background job that emails the user that their password
// changed. It returns [account.ErrPasswordInvalid] for a password outside the
// length rule, [emailaddress.ErrInvalid] for an invalid email,
// [ErrLinkInvalid] for a link that is malformed, unknown, used, expired, sent
// to an email the user no longer has, or owned by a deactivated user,
// [ErrEmailMismatch] for a live link sent to another email, and the context's
// error if it ends while waiting to hash.
//
// DESIGN: Complete has no throttle. The secret has 256 random bits, so
// guessing one is hopeless however fast the guesses come. Guesses are
// refused before the Argon2id hash, and the one budget identity's features
// hash from bounds the hashes in progress. Every refusal of the link itself
// is the same [ErrLinkInvalid], so a holder of an old link cannot tell a
// deactivated account from a used link.
//
// DESIGN: email must be the link's, so a link someone sends for an account
// they control cannot set its password for a person who types their own
// address (link fixation).
//
// DESIGN: a reset uses up every reset link of the account, not only its
// own. A reset link sets a password, so a used one must not work twice,
// and an older one, which someone else may hold, must not undo this
// reset. A reset leaves registration and email verification links alone:
// using one again changes nothing.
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

	// 2. Check the link without a lock, so a guessed secret costs no hash.
	state, err := s.storage.ReadPasswordReset(ctx, hash)
	if err != nil {
		return account.User{}, err
	}
	if err := checkCompletion(state, email, s.now()); err != nil {
		return account.User{}, err
	}

	// 3. Hash before storage takes its lock: Argon2id is slow.
	passwordHash, err := passwordhash.New(ctx, s.budget, input.Password)
	if err != nil {
		return account.User{}, err
	}
	return s.storage.CompletePasswordReset(ctx, hash, func(state CompleteState) (CompleteChange, error) {
		// 4. Check again under the lock: another completion or a
		// deactivation may have committed during the hash.
		changedAt := s.now()
		if err := checkCompletion(state, email, changedAt); err != nil {
			return CompleteChange{}, err
		}
		return CompleteChange{PasswordHash: passwordHash, ChangedAt: changedAt}, nil
	})
}

// checkCompletion returns [ErrLinkInvalid] unless state's link is live at
// now, was sent to its user's current email, and the user is active, and
// [ErrEmailMismatch] unless email is that link's.
func checkCompletion(state CompleteState, email string, now time.Time) error {
	if !state.Link.ExpiresAt.After(now) || state.Deactivated {
		return ErrLinkInvalid
	}
	// The link saved an exact copy of the email, which is already in
	// emailaddress.Parse's form, so any difference is another address.
	if state.Link.Email != state.User.Email {
		return ErrLinkInvalid
	}
	// Both are in emailaddress.Parse's form, so any difference is another
	// address.
	if email != state.Link.Email {
		return ErrEmailMismatch
	}
	return nil
}
