// Package maintenance says whether amplop is under maintenance, and starts and
// ends it.
package maintenance

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/util/memberid"
)

// ErrActive means amplop is under maintenance: only administrators can use
// amplop, and nobody can register or ask for a password reset.
var ErrActive = errors.New("amplop is under maintenance")

// State is whether amplop is under maintenance, and why.
type State struct {
	Active bool
	Reason Reason // empty while not Active
}

// Reason is why amplop is under maintenance.
type Reason string

// The reasons.
const (
	ReasonByHand  Reason = "by-hand" // an administrator or the host operator started it
	ReasonRestore Reason = "restore" // a recorded restore started it, and it lasts until its first end
)

// KeepsOut reports whether amplop keeps out an account with role while
// underMaintenance is true: everyone but an administrator.
func KeepsOut(role account.Role, underMaintenance bool) bool {
	return underMaintenance && role != account.RoleAdmin
}

// Action is what [Storage.UpdateMaintenance] does with the state.
type Action string

// The actions, each with what it saves.
const (
	ActionKeep  Action = ""      // nothing is saved
	ActionStart Action = "start" // maintenance starts, by hand
	ActionEnd   Action = "end"   // maintenance ends
)

// Change is what [Storage.UpdateMaintenance] saves. The zero value saves
// nothing.
type Change struct {
	Action Action
	// At is when maintenance starts or ends, which the audit event records.
	At time.Time
}

// Storage keeps whether amplop is under maintenance, and why.
type Storage interface {
	// ReadMaintenance returns the state, without a lock.
	ReadMaintenance(ctx context.Context) (State, error)

	// UpdateMaintenance locks the state, reads it, and calls update with it.
	// It saves the [Change] update returns and records that actorID started or
	// ended maintenance at its time, all in one transaction. The zero actorID
	// is the host operator. A zero Change saves and records nothing.
	UpdateMaintenance(ctx context.Context, actorID memberid.ID, update func(State) Change) error
}

// Service says whether amplop is under maintenance, and starts and ends it.
type Service struct {
	storage Storage
	now     func() time.Time
}

// New returns a [Service] that keeps its state in storage and dates each start
// and end of maintenance by now.
func New(storage Storage, now func() time.Time) *Service {
	return &Service{storage: storage, now: now}
}

// Active reports whether amplop is under maintenance.
func (s *Service) Active(ctx context.Context) (bool, error) {
	state, err := s.storage.ReadMaintenance(ctx)
	if err != nil {
		return false, err
	}
	return state.Active, nil
}

// CheckEnded returns [ErrActive] while amplop is under maintenance, and nil
// otherwise.
//
// DESIGN: neither it nor another reader of the state takes a lock. A request
// under way as maintenance starts can slip through, and lets nobody in: a
// sign-in gives a session that the next request refuses, a registration makes
// an account that can't sign in, and a password reset only sends its link.
func (s *Service) CheckEnded(ctx context.Context) error {
	active, err := s.Active(ctx)
	if err != nil {
		return err
	}
	if active {
		return ErrActive
	}
	return nil
}

// Start starts maintenance and records actorID as the administrator who
// started it. When amplop is already under maintenance, it succeeds and saves
// and records nothing.
func (s *Service) Start(ctx context.Context, actorID memberid.ID) error {
	_, err := s.start(ctx, actorID)
	return err
}

// StartAsOperator starts maintenance for the host operator, who is no account,
// and reports whether it did: false when amplop was under it already, and then
// nothing is saved or recorded.
func (s *Service) StartAsOperator(ctx context.Context) (bool, error) {
	return s.start(ctx, memberid.ID{})
}

// start starts maintenance for actorID and reports whether it did.
func (s *Service) start(ctx context.Context, actorID memberid.ID) (bool, error) {
	var started bool
	err := s.storage.UpdateMaintenance(ctx, actorID, func(state State) Change {
		// Under maintenance already: a start must not turn one that a restore
		// started into one started by hand.
		if state.Active {
			return Change{}
		}
		started = true
		return Change{Action: ActionStart, At: s.now()}
	})
	return started, err
}

// End ends maintenance and records actorID, an administrator, as who ended it.
// When amplop is not under maintenance, it succeeds and saves and records
// nothing.
func (s *Service) End(ctx context.Context, actorID memberid.ID) error {
	_, err := s.end(ctx, actorID)
	return err
}

// EndAsOperator ends maintenance for the host operator, who is no account, and
// returns the state it ended: the zero [State] when there was no maintenance,
// and then nothing is saved or recorded.
func (s *Service) EndAsOperator(ctx context.Context) (State, error) {
	return s.end(ctx, memberid.ID{})
}

// end ends maintenance for actorID and returns the state it ended.
func (s *Service) end(ctx context.Context, actorID memberid.ID) (State, error) {
	var ended State
	err := s.storage.UpdateMaintenance(ctx, actorID, func(state State) Change {
		// Not under maintenance: there is nothing to save or record.
		if !state.Active {
			return Change{}
		}
		ended = state
		return Change{Action: ActionEnd, At: s.now()}
	})
	return ended, err
}
