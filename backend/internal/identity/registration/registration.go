// Package registration lets visitors create member accounts while an
// administrator keeps registration open.
package registration

import (
	"context"
	"errors"
	"slices"
	"time"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/memberid"
)

// State is whether an administrator has opened registration.
type State string

// The two states an administrator can choose.
const (
	StateClosed State = "closed"
	StateOpen   State = "open"
)

// Status is whether visitors can register now.
type Status string

// The statuses registration can have.
const (
	StatusClosed Status = "closed"
	StatusOpen   Status = "open"
	// StatusPaused is open, but the current system email settings have not
	// passed a test, so registration links cannot be trusted to arrive.
	StatusPaused Status = "paused"
)

// Action is a change an administrator can ask of registration.
type Action string

// The actions; [Actions] lists them all.
const (
	ActionOpen  Action = "open"
	ActionClose Action = "close"
)

// Actions returns a new slice of every [Action], in the order the API
// lists them.
func Actions() []Action {
	return []Action{ActionOpen, ActionClose}
}

// LinkLifetime is how long a registration link works.
const LinkLifetime = 24 * time.Hour

// ErrSystemEmailNotTested means registration cannot open: no system email
// settings are saved, or the saved ones have not passed a test message.
var ErrSystemEmailNotTested = errors.New("system email has not passed a test")

// HTTP sends only open or closed; this guards other callers.
var errState = errors.New("unknown registration state")

// Record is the saved state and the system email settings in use, nil
// when none are saved.
type Record struct {
	State       State
	SystemEmail *systememail.Record
}

// StateChange is what [Storage.UpdateRegistration] saves: the state, and
// when the administrator set it, which the audit event records. The zero
// value saves nothing.
type StateChange struct {
	State State
	At    time.Time
}

// Settings is registration as shown to administrators.
type Settings struct {
	Status            Status
	SystemEmailTested bool
	AllowedActions    []Action // what [Service.Save] accepts now
}

// Storage keeps the registration state.
type Storage interface {
	// ReadRegistration returns the saved state.
	ReadRegistration(ctx context.Context) (Record, error)

	// UpdateRegistration locks the state, loads it, calls update, saves the
	// state update returns, and records that actorID opened or closed
	// registration at its time, all in one transaction. Closing also
	// deletes every registration attempt and link. A zero [StateChange]
	// saves and records nothing. An error from update rolls back and is
	// returned unchanged.
	UpdateRegistration(ctx context.Context, actorID memberid.ID, update func(Record) (StateChange, error)) error
}

// Service reads and saves the registration state.
type Service struct {
	storage Storage
	now     func() time.Time
}

// NewService returns a [Service] that keeps the state in storage and dates
// its saves by now.
func NewService(storage Storage, now func() time.Time) *Service {
	return &Service{storage: storage, now: now}
}

// Settings returns the saved state as a [Status], whether the system email
// settings in use passed a test, and the actions [Service.Save] accepts now.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	record, err := s.storage.ReadRegistration(ctx)
	if err != nil {
		return Settings{}, err
	}
	return settingsOf(record), nil
}

// Save sets the state, records actorID as the administrator who set it, and
// returns the settings. A save of the state already saved succeeds and saves
// and records nothing. Otherwise opening returns [ErrSystemEmailNotTested]
// while the system email settings in use have not passed a test; closing
// always succeeds.
//
// DESIGN: Closing deletes every registration attempt and link, so no email or
// client address is kept while registration stays closed. The cost: a link
// sent before a close stops working, even after registration reopens, and
// reopening starts the limits from zero.
func (s *Service) Save(ctx context.Context, actorID memberid.ID, state State) (Settings, error) {
	// 1. Refuse an unknown state before storage.
	if state != StateOpen && state != StateClosed {
		return Settings{}, errState
	}

	// 2. Under the lock, keep the state already saved, refuse opening with
	// untested system email, or save.
	var saved Record
	err := s.storage.UpdateRegistration(ctx, actorID, func(current Record) (StateChange, error) {
		saved = current
		// The state asked for is already saved, so there is nothing to save
		// or record, whatever the system email settings are now.
		if current.State == state {
			return StateChange{}, nil
		}
		if state == StateOpen && !slices.Contains(allowedActions(current), ActionOpen) {
			return StateChange{}, ErrSystemEmailNotTested
		}
		saved = Record{State: state, SystemEmail: current.SystemEmail}
		return StateChange{State: state, At: s.now().UTC()}, nil
	})
	if err != nil {
		return Settings{}, err
	}
	return settingsOf(saved), nil
}

// settingsOf returns record as shown to administrators.
func settingsOf(record Record) Settings {
	return Settings{
		Status:            statusOf(record),
		SystemEmailTested: tested(record),
		AllowedActions:    allowedActions(record),
	}
}

// allowedActions returns the actions [Service.Save] accepts with record in
// place: closing always, opening once the system email settings in use
// passed a test, since visitors get their link by email. Either may change
// nothing.
//
// DESIGN: Closing is never refused, so Save checks only opening against
// this list; a rule that ever refuses closing must be checked there too.
func allowedActions(record Record) []Action {
	if !tested(record) {
		return []Action{ActionClose}
	}
	return []Action{ActionOpen, ActionClose}
}

// statusOf returns whether visitors can register with record in place.
//
// DESIGN: An administrator saving new system email settings clears their tested
// time. Registration then pauses rather than closing, so a passing test
// resumes it without anyone reopening it.
func statusOf(record Record) Status {
	if record.State != StateOpen {
		return StatusClosed
	}
	if !tested(record) {
		return StatusPaused
	}
	return StatusOpen
}

// tested reports whether the system email settings record holds passed a
// test, as system email judges them.
func tested(record Record) bool {
	_, err := systememail.CheckSettings(record.SystemEmail, true)
	return err == nil
}
