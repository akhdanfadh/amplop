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
	TOTPRequired  bool
	EmailVerified bool
	// UnderMaintenance means amplop is under maintenance, so this user is an
	// administrator.
	UnderMaintenance bool
}

// IdentityState is a session and its account, with the account's factor
// and email verification state, and whether amplop is under maintenance, as
// one statement reads them.
type IdentityState struct {
	Session       State
	User          account.User
	TOTPConfirmed bool
	EmailVerified bool
	// UnderMaintenance means only administrators get in.
	UnderMaintenance bool
}

// Authenticated is a checked session and the user's current identity.
type Authenticated struct {
	Identity Identity
	Session  Reference
}

// Current returns a checked session reference and current account identity.
// It returns [ErrUnauthenticated] for a member's session while amplop is under
// maintenance, and keeps it for after maintenance ends. It writes the last use
// only when the saved one is at least [TouchInterval] old.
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
	// 1. Keep a member out under maintenance, before the last use is written: a
	// refused request is no use of the session. A sign-in is refused already
	// then, so this matters for a session saved as the restore ended, by a copy
	// that had not stopped yet, and when the state is set straight in the
	// database.
	if maintenance.KeepsOut(state.User.Role, state.UnderMaintenance) {
		return Authenticated{}, ErrUnauthenticated
	}
	// 2. Write the last use, once nothing refuses the request.
	if !checked.LastUsedAt.Equal(state.Session.LastUsedAt) {
		if err := s.storage.TouchSession(ctx, hash, checked.LastUsedAt); err != nil {
			return Authenticated{}, err
		}
	}

	identity := Identity{
		User: state.User, Access: access.Member, EmailVerified: state.EmailVerified,
		UnderMaintenance: state.UnderMaintenance,
	}
	if state.User.Role == account.RoleAdmin {
		identity.Access = access.Admin
		// Until the web app stops leading such an account to setup (#293).
		identity.TOTPRequired = !state.TOTPConfirmed
	}

	return Authenticated{Identity: identity, Session: Reference{hash: hash, id: state.Session.ID, expiresAt: state.Session.ExpiresAt}}, nil
}
