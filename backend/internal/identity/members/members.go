// Package members lets administrators list accounts and deactivate or
// reactivate members.
//
// DESIGN: The name is plural because its callers need member as the name
// for one member, as strings leaves string free.
package members

import (
	"context"
	"errors"
	"slices"
	"time"

	"amplop/internal/identity/account"
)

// ErrAdminTarget means a change targets an administrator, the acting one
// included. Only members can be deactivated or reactivated.
var ErrAdminTarget = errors.New("administrators cannot be deactivated or reactivated")

// Member is an account as administrators see it in the member list, which
// includes administrators. It holds nothing about the account's mail or
// activity.
type Member struct {
	account.User
	JoinedAt      time.Time
	EmailVerified bool
	TOTPEnabled   bool       // a confirmed factor; an unconfirmed enrollment is not one
	DeactivatedAt *time.Time // nil: the account is active
}

// Action is a status change: one an administrator asks of an account,
// and the one [Storage.UpdateMember] saves.
type Action int

// The status changes, each with what it saves.
const (
	ActionKeep       Action = iota // nothing is saved
	ActionDeactivate               // the member is deactivated at [Change.At]
	ActionReactivate               // the member is active again
)

// Actions are the actions an administrator can ask of an account, in the
// order the API lists them; [ActionKeep] is none.
var Actions = []Action{ActionDeactivate, ActionReactivate}

// AllowedActions returns the actions [Service] accepts for m: deactivating
// and reactivating a member, either of which may change nothing, and none
// for an administrator.
func (m Member) AllowedActions() []Action {
	if m.Role != account.RoleMember {
		return nil
	}
	return []Action{ActionDeactivate, ActionReactivate}
}

// Change is what [Storage.UpdateMember] saves. The zero value saves
// nothing.
type Change struct {
	Action Action
	// At is when the change happens: the deactivation's time for
	// [ActionDeactivate], and the audit event's for either action.
	At time.Time
}

// Storage keeps accounts' status for administrators.
type Storage interface {
	// ReadMembers lists every account, oldest first.
	ReadMembers(ctx context.Context) ([]Member, error)

	// UpdateMember locks the member's account, reads it, and calls update.
	// For [ActionDeactivate] it saves the time and deletes the member's
	// sessions, sign-in challenges, email verification links, and password
	// reset links; for [ActionReactivate] it clears the time. Either change
	// records an audit event at the change's time, with actorID as actor and
	// the member as target, all in one transaction. It returns the member as
	// saved. A missing member returns [account.ErrUserNotFound]. An error
	// from update rolls back and is returned unchanged.
	UpdateMember(ctx context.Context, actorID, memberID int64, update func(Member) (Change, error)) (Member, error)
}

// Service lets administrators list accounts and deactivate or reactivate
// members.
type Service struct {
	storage Storage
	now     func() time.Time
}

// NewService returns a [Service] that saves through storage and dates
// status changes with now.
func NewService(storage Storage, now func() time.Time) *Service {
	return &Service{storage: storage, now: now}
}

// List returns every account, oldest first.
func (m *Service) List(ctx context.Context) ([]Member, error) {
	return m.storage.ReadMembers(ctx)
}

// Deactivate deactivates the member with memberID on behalf of the
// administrator with actorID, ending the member's sessions, and returns the
// updated member. A member already deactivated is returned unchanged. It
// returns [ErrAdminTarget] for an administrator and
// [account.ErrUserNotFound] for an unknown account.
func (m *Service) Deactivate(ctx context.Context, actorID, memberID int64) (Member, error) {
	return m.storage.UpdateMember(ctx, actorID, memberID, func(member Member) (Change, error) {
		if !slices.Contains(member.AllowedActions(), ActionDeactivate) {
			return Change{}, ErrAdminTarget
		}
		if member.DeactivatedAt != nil {
			return Change{}, nil
		}
		return Change{Action: ActionDeactivate, At: m.now().UTC()}, nil
	})
}

// Reactivate makes the member with memberID active again on behalf of the
// administrator with actorID and returns the updated member. An active
// member is returned unchanged. It returns [ErrAdminTarget] for an
// administrator and [account.ErrUserNotFound] for an unknown account.
func (m *Service) Reactivate(ctx context.Context, actorID, memberID int64) (Member, error) {
	return m.storage.UpdateMember(ctx, actorID, memberID, func(member Member) (Change, error) {
		if !slices.Contains(member.AllowedActions(), ActionReactivate) {
			return Change{}, ErrAdminTarget
		}
		if member.DeactivatedAt == nil {
			return Change{}, nil
		}
		return Change{Action: ActionReactivate, At: m.now().UTC()}, nil
	})
}
