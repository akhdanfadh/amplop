// Package maintenance says whether amplop is under maintenance, and ends it.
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

// KeepsOut reports whether amplop keeps out an account with role while
// underMaintenance is true: everyone but an administrator.
func KeepsOut(role account.Role, underMaintenance bool) bool {
	return underMaintenance && role != account.RoleAdmin
}

// Action is what [Storage.UpdateMaintenance] does with the state.
type Action string

// The actions, each with what it saves.
const (
	ActionKeep Action = ""    // nothing is saved
	ActionEnd  Action = "end" // maintenance ends
)

// Change is what [Storage.UpdateMaintenance] saves. The zero value saves
// nothing.
type Change struct {
	Action Action
	// At is when maintenance ends, which the audit event records.
	At time.Time
}

// Storage keeps whether amplop is under maintenance.
type Storage interface {
	// ReadMaintenance reports whether amplop is under maintenance, without a
	// lock.
	ReadMaintenance(ctx context.Context) (active bool, err error)

	// UpdateMaintenance locks the state, reads it, and calls update with it.
	// It saves the [Change] update returns and records that actorID ended
	// maintenance at its time, all in one transaction. The zero actorID
	// is the host operator. A zero Change saves and records nothing. An error
	// from update saves and records nothing too, and is returned.
	UpdateMaintenance(ctx context.Context, actorID memberid.ID, update func(active bool) (Change, error)) error
}

// Service says whether amplop is under maintenance, and ends it.
type Service struct {
	storage Storage
	now     func() time.Time
}

// New returns a [Service] that keeps its state in storage and dates the end of
// maintenance by now.
func New(storage Storage, now func() time.Time) *Service {
	return &Service{storage: storage, now: now}
}

// Active reports whether amplop is under maintenance.
func (s *Service) Active(ctx context.Context) (bool, error) {
	return s.storage.ReadMaintenance(ctx)
}

// CheckEnded returns [ErrActive] while amplop is under maintenance, and nil
// otherwise.
//
// DESIGN: it takes no lock. While a copy runs, the state changes only when
// maintenance ends, so a request can be refused a moment too long and is never
// let through too early.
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

// End ends maintenance and records actorID, an administrator, as who ended it.
// When amplop is not under maintenance, it succeeds and saves and records
// nothing. proven is the handler's answer from verifyPasswordProof, never a
// value from the request: without it, ending a maintenance returns
// [account.ErrInvalidCredentials].
func (s *Service) End(ctx context.Context, actorID memberid.ID, proven bool) error {
	_, err := s.end(ctx, actorID, proven)
	return err
}

// EndAsOperator ends maintenance for the host operator, who is no account, and
// reports whether amplop was under it. When it was not, nothing is saved or
// recorded.
func (s *Service) EndAsOperator(ctx context.Context) (bool, error) {
	// Whoever runs a command has the host, so no password proves more.
	const hostOperator = true
	return s.end(ctx, memberid.ID{}, hostOperator)
}

// end ends maintenance for actorID and reports whether amplop was under it.
// proven says that the actor may end it.
func (s *Service) end(ctx context.Context, actorID memberid.ID, proven bool) (bool, error) {
	var ended bool
	err := s.storage.UpdateMaintenance(ctx, actorID, func(active bool) (Change, error) {
		// Not under maintenance: there is nothing to save or record.
		if !active {
			return Change{}, nil
		}
		// The end lets members back in, also one deactivated after the backup
		// was made.
		if !proven {
			return Change{}, account.ErrInvalidCredentials
		}
		ended = true
		return Change{Action: ActionEnd, At: s.now()}, nil
	})
	return ended, err
}
