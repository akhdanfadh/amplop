package emailverification

import (
	"context"
	"errors"
	"time"

	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// ErrLinkInvalid means a link is malformed, unknown, expired, sent to an
// address the user no longer has, or owned by a deactivated user.
var ErrLinkInvalid = errors.New("email verification link is not valid")

// RedeemState is what [Storage.RedeemEmailVerification] reads under the
// user's lock.
type RedeemState struct {
	Link     Link
	Email    string // the user's current email
	Verified bool
}

// RedeemChange is the verified time to save, which the audit event records
// too, nil to keep the user's current one and record nothing.
type RedeemChange struct {
	VerifiedAt *time.Time
}

// Redeem verifies the address the link with secret was sent to, and returns
// it, the one its account signs in with. A link for an already verified user,
// e.g. the same link sent again after a lost answer, succeeds and keeps their
// verified time. Links stay until they expire. It returns [ErrLinkInvalid] for
// a link that is malformed, unknown, expired, sent to an address the user no
// longer has, or owned by a deactivated user.
//
// DESIGN: Redeem has no throttle. The secret has 256 random bits, so guessing
// one is hopeless however fast the guesses come.
func (s *Service) Redeem(ctx context.Context, secret sensitive.Text) (string, error) {
	hash, err := randomsecret.Hash(secret)
	if err != nil {
		return "", ErrLinkInvalid
	}

	// Under the user's lock, check the link and save the verified time.
	var email string
	err = s.storage.RedeemEmailVerification(ctx, hash, func(state RedeemState) (RedeemChange, error) {
		now := s.now()
		// The link saved an exact copy of the email, which is already in
		// emailaddress.Parse's form, so any difference is another address.
		if !state.Link.ExpiresAt.After(now) || state.Link.Email != state.Email {
			return RedeemChange{}, ErrLinkInvalid
		}
		email = state.Email
		// A link stays until it expires, so a repeat after a lost answer, or
		// another link to the same address, lands here. It keeps the verified
		// time and gets no second event.
		if state.Verified {
			return RedeemChange{}, nil
		}
		return RedeemChange{VerifiedAt: &now}, nil
	})
	if err != nil {
		return "", err
	}
	return email, nil
}
