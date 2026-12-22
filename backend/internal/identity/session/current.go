package session

import (
	"context"
	"errors"

	"amplop/internal/identity/account"
	"amplop/internal/util/access"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// ErrUnauthenticated means no valid session identifies a current user.
var ErrUnauthenticated = errors.New("unauthenticated")

var errInvalidRole = errors.New("invalid user role")

// Identity is the current user and the access allowed for this request.
// An administrator without confirmed TOTP has enrollment access.
type Identity struct {
	User          account.User
	Access        access.Level
	TOTPRequired  bool
	EmailVerified bool
}

// IdentityState is a session and its account, with the account's factor
// and email verification state, as one statement reads them.
type IdentityState struct {
	Session       State
	User          account.User
	TOTPConfirmed bool
	EmailVerified bool
}

// Authenticated is a checked session and the user's current identity.
type Authenticated struct {
	Identity Identity
	Session  Reference
}

// Current returns a checked session reference and current account identity.
// It deletes expired sessions, and writes the last use only when the saved
// one is at least [TouchInterval] old.
func (s *Service) Current(ctx context.Context, secret sensitive.Text) (Authenticated, error) {
	// 1. Refuse a malformed secret before any storage.
	hash, err := randomsecret.Hash(secret)
	if err != nil {
		return Authenticated{}, ErrUnauthenticated
	}

	// 2. Read the session with its account, in one statement, and check it.
	// Nothing is locked: a check beside this one may also write the last use
	// or delete the expired row, and either order ends in a valid state.
	state, err := s.storage.ReadSessionIdentity(ctx, hash)
	if errors.Is(err, ErrNotFound) {
		return Authenticated{}, ErrUnauthenticated
	}
	if err != nil {
		return Authenticated{}, err
	}
	checked, err := checkSession(state.Session, s.now)
	if errors.Is(err, errExpired) {
		// Delete the row before reporting it, so an expired session is gone
		// once its owner was told.
		if err := s.storage.DeleteSession(ctx, hash); err != nil {
			return Authenticated{}, err
		}
		return Authenticated{}, ErrUnauthenticated
	}
	if err != nil {
		return Authenticated{}, err
	}
	if !checked.LastUsedAt.Equal(state.Session.LastUsedAt) {
		if err := s.storage.TouchSession(ctx, hash, checked.LastUsedAt); err != nil {
			return Authenticated{}, err
		}
	}

	// 3. Give the account the access its role and factor allow.
	user := state.User
	if user.Role != account.RoleMember && user.Role != account.RoleAdmin {
		return Authenticated{}, errInvalidRole
	}

	// Role alone is insufficient: an administrator without a confirmed
	// factor may only set one up, because for an administrator the password
	// alone must not open mail or administration.
	identity := Identity{User: user, Access: access.Member, EmailVerified: state.EmailVerified}
	if user.Role == account.RoleAdmin {
		identity.TOTPRequired = !state.TOTPConfirmed
		identity.Access = access.Admin
		if !state.TOTPConfirmed {
			identity.Access = access.Enrollment
		}
	}

	return Authenticated{Identity: identity, Session: Reference{hash: hash, id: state.Session.ID}}, nil
}
