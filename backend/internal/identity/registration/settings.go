package registration

import (
	"context"
	"errors"
	"slices"
	"time"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/memberid"
)

// ErrSystemEmailNotTested means registration cannot open: no system email
// settings are saved, or the saved ones have not passed a test message.
var ErrSystemEmailNotTested = errors.New("system email has not passed a test")

// Change is what [Storage.UpdateRegistration] saves. The zero value saves
// nothing.
type Change struct {
	Action Action
	// At is when the administrator opened or closed registration, which
	// the audit event records.
	At time.Time
}

// Settings is registration as shown to administrators.
type Settings struct {
	Status            Status
	SystemEmailTested bool
	AllowedActions    []Action // what [Service.Open] and [Service.Close] accept now
}

// Settings returns the saved state as a [Status], whether the system email
// settings in use passed a test, and the actions [Service.Open] and
// [Service.Close] accept now.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	record, err := s.storage.ReadRegistration(ctx)
	if err != nil {
		return Settings{}, err
	}
	return settingsOf(record), nil
}

// Open opens registration, records actorID as the administrator who opened
// it, and returns the settings. Opening registration already open succeeds
// and saves and records nothing, even while it is paused. Otherwise it
// returns [ErrSystemEmailNotTested] while the system email settings in use
// have not passed a test.
func (s *Service) Open(ctx context.Context, actorID memberid.ID) (Settings, error) {
	saved, err := s.storage.UpdateRegistration(ctx, actorID, func(current Record) (Change, error) {
		// Already open: there is nothing to save or record, whatever the
		// system email settings are now.
		if current.Open {
			return Change{}, nil
		}
		if !slices.Contains(allowedActions(current), ActionOpen) {
			return Change{}, ErrSystemEmailNotTested
		}
		return Change{Action: ActionOpen, At: s.now().UTC()}, nil
	})
	if err != nil {
		return Settings{}, err
	}
	return settingsOf(saved), nil
}

// Close closes registration, records actorID as the administrator who
// closed it, and returns the settings. Closing registration already closed
// succeeds and saves and records nothing.
//
// DESIGN: Closing deletes every registration attempt and link, so no email or
// client address is kept while registration stays closed. The cost: a link
// sent before a close stops working, even after registration reopens, and
// reopening starts the limits from zero.
func (s *Service) Close(ctx context.Context, actorID memberid.ID) (Settings, error) {
	saved, err := s.storage.UpdateRegistration(ctx, actorID, func(current Record) (Change, error) {
		if !current.Open {
			return Change{}, nil
		}
		return Change{Action: ActionClose, At: s.now().UTC()}, nil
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

// allowedActions returns the actions [Service.Open] and [Service.Close]
// accept with record in place: closing always, opening once the system
// email settings in use passed a test, since visitors get their link by
// email. Either may change nothing.
//
// DESIGN: Closing is never refused, so only [Service.Open] checks this
// list; a rule that ever refuses closing must be checked in
// [Service.Close] too.
func allowedActions(record Record) []Action {
	if !tested(record) {
		return []Action{ActionClose}
	}
	return Actions()
}

// statusOf returns whether visitors can register with record in place.
//
// DESIGN: An administrator saving new system email settings clears their tested
// time. Registration then pauses rather than closing, so a passing test
// resumes it without anyone reopening it.
func statusOf(record Record) Status {
	if !record.Open {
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
