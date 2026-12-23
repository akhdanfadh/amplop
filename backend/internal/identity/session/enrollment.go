package session

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/sensitive"
)

// EnrollmentState is what a finish reads while the member is locked.
type EnrollmentState struct {
	Factor  *totp.Factor
	Waiting *totp.Waiting
}

// EnrollmentChange must be committed together. BackupHashes become the
// active backup codes; storage deletes the waiting set, display copy
// included.
type EnrollmentChange struct {
	Factor       totp.Factor
	Session      State
	BackupHashes []passwordhash.Hash
}

// Finished is what a finished enrollment gives the browser: the secret
// of the replacement session's cookie with when that expires, and how
// many backup codes are now active.
type Finished struct {
	Secret          sensitive.Text
	ExpiresAt       time.Time
	BackupCodesLeft int
}

// FinishEnrollment turns two-factor authentication on once the person has
// saved the backup codes that token came with: the enrollment's code was
// checked, and the codes become active. It ends every session and returns
// the replacement, which keeps the device details of this request, with
// the count of active codes. It returns [totp.ErrNotPending],
// [totp.ErrAlreadyOn], [totp.ErrEnrollmentExpired], or [totp.ErrNotWaiting]
// when no live set waits for token, [ErrUnauthenticated] when current was
// ended since it was checked, and [account.ErrUserNotFound] when its user
// was deactivated.
//
// DESIGN: no limit counts wrong tokens, since a token is 256 random bits and
// cannot be guessed. A lost answer loses nothing secret: either nothing was
// saved and the same request works again, or two-factor is on and the person
// already has the codes.
func (s *Service) FinishEnrollment(ctx context.Context, current Authenticated, token sensitive.Text, device Device) (Finished, error) {
	userID := current.Identity.User.ID
	issued := newSession(device, maxLifetime, s.now)
	var active int
	err := s.storage.FinishTOTP(ctx, userID, current.Session.hash, func(state EnrollmentState) (EnrollmentChange, error) {
		// 1. Refuse anything but a live enrollment whose codes wait for this
		// token. The token proves this browser received the codes, which a
		// stolen session cookie alone cannot. It was shown only to the session
		// that started the enrollment, so that needs no check here.
		now := s.now()
		if state.Factor == nil {
			return EnrollmentChange{}, totp.ErrNotPending
		}
		if state.Factor.ConfirmedAt != nil {
			return EnrollmentChange{}, totp.ErrAlreadyOn
		}
		if err := totp.CheckEnrollment(*state.Factor, now); err != nil {
			return EnrollmentChange{}, err
		}
		if err := totp.VerifyWaiting(state.Waiting, token, now); err != nil {
			return EnrollmentChange{}, err
		}

		// Describe the change without mutating the loaded factor before commit.
		factor := *state.Factor
		confirmedAt := now.UTC()
		factor.ConfirmedAt = &confirmedAt
		active = len(state.Waiting.Hashes)
		return EnrollmentChange{Factor: factor, Session: issued.state, BackupHashes: state.Waiting.Hashes}, nil
	})
	// The session was ended since Current checked it: a new one would undo
	// that.
	if errors.Is(err, ErrNotFound) {
		return Finished{}, ErrUnauthenticated
	}
	if err != nil {
		return Finished{}, err
	}

	// 2. Reveal the cookie secret only after storage commits.
	return Finished{Secret: issued.secret, ExpiresAt: issued.state.ExpiresAt, BackupCodesLeft: active}, nil
}
