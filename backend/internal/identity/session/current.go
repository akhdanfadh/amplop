package session

import (
	"context"
	"errors"

	"amplop/internal/identity/account"
	"amplop/internal/identity/maintenance"
	"amplop/internal/util/access"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// ErrUnauthenticated means no valid session identifies a current user.
var ErrUnauthenticated = errors.New("unauthenticated")

// Identity is the current user and the access allowed for this request.
type Identity struct {
	User          account.User
	Access        access.Level
	EmailVerified bool
	// Maintenance is whether amplop is under maintenance, and why.
	Maintenance maintenance.State
	// KeptOut reports whether maintenance keeps the account out
	// ([maintenance.KeepsOut]). Access is then [access.Session].
	KeptOut bool
}

// IdentityState is a session and its account, with whether the account's email
// is verified and whether and why amplop is under maintenance, as one statement
// reads them.
type IdentityState struct {
	Session       State
	User          account.User
	EmailVerified bool
	// Maintenance, while active, lets only administrators in.
	Maintenance maintenance.State
}

// Authenticated is a checked session and the user's current identity.
type Authenticated struct {
	Identity Identity
	Session  Reference
}

// Current returns a checked session reference and current account identity.
// A member's session while amplop is under maintenance has [access.Session]
// alone. The last use is written only when the saved one is at least
// [TouchInterval] old.
func (s *Service) Current(ctx context.Context, secret sensitive.Text) (Authenticated, error) {
	hash, err := randomsecret.Hash(secret)
	if err != nil {
		return Authenticated{}, ErrUnauthenticated
	}

	// Nothing is locked: a check beside this one may also write the last use,
	// and either order ends in a valid state.
	state, err := s.storage.ReadSessionIdentity(ctx, hash)
	if errors.Is(err, ErrNotFound) {
		return Authenticated{}, ErrUnauthenticated
	}
	if err != nil {
		return Authenticated{}, err
	}
	checked, err := checkSession(state.Session, s.now)
	// An expired session's row stays: its member's next sign-in or the
	// cleanup deletes it.
	if err != nil {
		return Authenticated{}, ErrUnauthenticated
	}
	if !checked.LastUsedAt.Equal(state.Session.LastUsedAt) {
		if err := s.storage.TouchSession(ctx, hash, checked.LastUsedAt); err != nil {
			return Authenticated{}, err
		}
	}

	identity := Identity{
		User: state.User, Access: access.Member, EmailVerified: state.EmailVerified,
		Maintenance: state.Maintenance,
		KeptOut:     maintenance.KeepsOut(state.User.Role, state.Maintenance.Active),
	}
	// The session stays, so its member carries on once maintenance ends.
	if identity.KeptOut {
		identity.Access = access.Session
	}
	if state.User.Role == account.RoleAdmin {
		identity.Access = access.Admin
	}

	return Authenticated{Identity: identity, Session: Reference{hash: hash, id: state.Session.ID, expiresAt: state.Session.ExpiresAt}}, nil
}
