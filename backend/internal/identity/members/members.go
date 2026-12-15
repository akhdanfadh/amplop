// Package members, plural so its callers keep member for one member, lets
// administrators list accounts and deactivate or reactivate members.
package members

import (
	"context"
	"errors"
	"slices"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/util/memberid"
)

// ErrAdminTarget means a change targets an administrator, the acting one
// included. Only members can be deactivated or reactivated.
var ErrAdminTarget = errors.New("administrators cannot be deactivated or reactivated")

// Member is an account as administrators see it in the member list, which
// includes administrators. It holds nothing about the account's mail or
// activity.
type Member struct {
	State
	JoinedAt      time.Time
	EmailVerified bool
	TOTPEnabled   bool // a confirmed factor; an unconfirmed enrollment is not one
}

// State is what a status change is decided from: the account and when it
// was deactivated.
type State struct {
	account.User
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

// Actions returns a new slice of the actions an administrator can ask of an
// account, in the order the API lists them; [ActionKeep] is none.
func Actions() []Action {
	return []Action{ActionDeactivate, ActionReactivate}
}

// AllowedActions returns the actions [Service] accepts for s: deactivating
// and reactivating a member, either of which may change nothing, and none
// for an administrator.
func (s State) AllowedActions() []Action {
	// No administrator can be deactivated, the acting one included, so an
	// instance never loses its last administrator this way.
	if s.Role != account.RoleMember {
		return nil
	}
	return Actions()
}

// Change is what [Storage.UpdateMember] saves. The zero value saves
// nothing.
type Change struct {
	Action Action
	// At is when the change happens: the deactivation's time for
	// [ActionDeactivate], and the audit event's for either action.
	At time.Time
}

// Service lets administrators list accounts and deactivate or reactivate
// members.
type Service struct {
	storage Storage
	now     func() time.Time
}

// New returns a [Service] that saves through storage and dates status
// changes with now.
func New(storage Storage, now func() time.Time) *Service {
	return &Service{storage: storage, now: now}
}

// List returns every account, oldest first.
func (m *Service) List(ctx context.Context) ([]Member, error) {
	return m.storage.ReadMembers(ctx)
}

// Deactivate deactivates the member with memberID on behalf of the
// administrator with actorID and returns the updated member. A member
// already deactivated is returned unchanged. It returns [ErrAdminTarget]
// for an administrator and [account.ErrUserNotFound] for an unknown account.
func (m *Service) Deactivate(ctx context.Context, actorID, memberID memberid.ID) (Member, error) {
	return m.storage.UpdateMember(ctx, actorID, memberID, func(state State) (Change, error) {
		if !slices.Contains(state.AllowedActions(), ActionDeactivate) {
			return Change{}, ErrAdminTarget
		}
		if state.DeactivatedAt != nil {
			return Change{}, nil
		}
		return Change{Action: ActionDeactivate, At: m.now().UTC()}, nil
	})
}

// Reactivate makes the member with memberID active again on behalf of the
// administrator with actorID and returns the updated member. An active
// member is returned unchanged. It returns [ErrAdminTarget] for an
// administrator and [account.ErrUserNotFound] for an unknown account.
func (m *Service) Reactivate(ctx context.Context, actorID, memberID memberid.ID) (Member, error) {
	return m.storage.UpdateMember(ctx, actorID, memberID, func(state State) (Change, error) {
		if !slices.Contains(state.AllowedActions(), ActionReactivate) {
			return Change{}, ErrAdminTarget
		}
		if state.DeactivatedAt == nil {
			return Change{}, nil
		}
		return Change{Action: ActionReactivate, At: m.now().UTC()}, nil
	})
}
