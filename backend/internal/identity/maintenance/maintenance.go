// Package maintenance says whether amplop is under maintenance, starts and ends
// it, and keeps the choice of what the end of a restore's maintenance does with
// members' passwords.
package maintenance

import (
	"context"
	"errors"
	"slices"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/util/memberid"
)

// ErrActive means amplop is under maintenance: only administrators can use
// amplop, and nobody can register or ask for a password reset.
var ErrActive = errors.New("amplop is under maintenance")

// ErrSystemEmailNotTested means an end of maintenance would expire an active
// member's password, and system email has passed no test message since the
// restore.
var ErrSystemEmailNotTested = errors.New("system email has passed no test since the restore")

// ErrNoPasswordChoice means there is nothing to choose: no restore's
// maintenance is on, or amplop has no member.
var ErrNoPasswordChoice = errors.New("there is no choice about passwords")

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

// Action is something [Storage.UpdateMaintenance] can do with maintenance.
type Action string

// The actions, each with what it saves.
const (
	ActionKeep            Action = ""                 // nothing is saved
	ActionStart           Action = "start"            // maintenance starts, by hand
	ActionEnd             Action = "end"              // maintenance ends
	ActionChoosePasswords Action = "choose-passwords" // the choice about members' passwords changes
)

// Actions returns every [Action] a client can be offered.
func Actions() []Action {
	return []Action{ActionStart, ActionEnd, ActionChoosePasswords}
}

// Details is the state with what its end depends on.
type Details struct {
	State
	KeepPasswords    bool                // the restore's end leaves members' passwords
	HasMembers       bool                // an account that is no administrator's exists
	HasActiveMembers bool                // and one of them is not deactivated
	AdminExpired     bool                // the restore stopped an administrator's password
	SystemEmail      *systememail.Record // nil: none saved
	RestoredAt       *time.Time          // when the last restore was recorded; nil: none
}

// allowedActions returns what the service accepts now that would change
// something.
func allowedActions(details Details) []Action {
	if !details.Active {
		return []Action{ActionStart}
	}
	afterRestore := details.Reason == ReasonRestore
	var actions []Action
	// Members whose passwords expire get their link by email, so it must be
	// seen to work first.
	if !afterRestore || details.KeepPasswords || !details.HasActiveMembers || testedSinceRestore(details) {
		actions = append(actions, ActionEnd)
	}
	if afterRestore && details.HasMembers {
		actions = append(actions, ActionChoosePasswords)
	}
	return actions
}

// testedSinceRestore reports whether system email has passed a test message
// since the last restore, false when none was recorded. The settings came back
// with the backup, and their tested time with them.
func testedSinceRestore(details Details) bool {
	if _, err := systememail.CheckSettings(details.SystemEmail, true); err != nil {
		return false
	}
	return details.RestoredAt != nil && details.SystemEmail.TestedAt.After(*details.RestoredAt)
}

// Change is what [Storage.UpdateMaintenance] saves. The zero value saves
// nothing.
type Change struct {
	Action Action
	// At is when it happens, which the audit event records.
	At time.Time
	// KeepPasswords is the new choice, for [ActionChoosePasswords].
	KeepPasswords bool
	// ExpirePasswords expires every member's password at At.
	ExpirePasswords bool
}

// MemberPasswords is what an end of maintenance did with members' passwords.
type MemberPasswords string

// What an end can do with them.
const (
	PasswordsUndecided MemberPasswords = ""        // nothing to decide on: no restore's end, or no member
	PasswordsExpired   MemberPasswords = "expired" // each member needs a new one
	PasswordsKept      MemberPasswords = "kept"    // they stay as the backup held them
)

// Ending is what an end of maintenance did. With [ErrSystemEmailNotTested] it
// did nothing, and only AdminExpired is set, which the advice to give depends
// on.
type Ending struct {
	// Ended and AfterRestore say whether there was maintenance, and whether a
	// restore started it. When there was none, nothing changed.
	Ended        bool
	AfterRestore bool
	// MemberPasswords is what became of members' passwords.
	MemberPasswords MemberPasswords
	// AdminExpired reports, at the end of a restore's maintenance, refused or
	// not, that the restore stopped an administrator's password and nobody has
	// set a new one. At any other end it is false, whatever that password is.
	AdminExpired bool
}

// Storage keeps whether amplop is under maintenance, why, and the choice about
// members' passwords.
type Storage interface {
	// ReadMaintenance returns the state, without a lock.
	ReadMaintenance(ctx context.Context) (State, error)

	// ReadMaintenanceDetails returns the state with what its end depends on,
	// without a lock.
	ReadMaintenanceDetails(ctx context.Context) (Details, error)

	// UpdateMaintenance locks the state, reads the [Details], and calls update
	// with them. It saves the [Change] update returns and records, at its time,
	// that actorID started or ended maintenance, or kept or stopped passwords,
	// all in one transaction. The zero actorID is the host operator. A zero
	// Change saves and records nothing. With [Change.ExpirePasswords] it records
	// that too, and expires the passwords after it: the events reach the
	// administrator's users row, which the lock order allows only before a write
	// to users. The end of a restore's maintenance also saves, if system email
	// has passed a test, an email about the restore to each active account that
	// has none sent or on its way. An error from update saves and records nothing,
	// and is returned.
	UpdateMaintenance(ctx context.Context, actorID memberid.ID, update func(Details) (Change, error)) error
}

// Service says whether amplop is under maintenance, starts and ends it, and
// keeps the choice about members' passwords.
type Service struct {
	storage Storage
	now     func() time.Time
}

// New returns a [Service] that keeps its state in storage and dates each start
// and end of maintenance, and each choice about passwords, by now.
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

// Settings is what can be done to maintenance now, and the choice its end
// carries out.
type Settings struct {
	// KeepPasswords reports that the end of a restore's maintenance leaves
	// members' passwords as they are.
	KeepPasswords bool
	// AllowedActions are what the service accepts now.
	AllowedActions []Action
	// SystemEmailTestedSinceRestore reports whether system email has passed a
	// test message since the last restore.
	SystemEmailTestedSinceRestore bool
}

// settingsOf returns the [Settings] of details.
func settingsOf(details Details) Settings {
	return Settings{
		KeepPasswords:                 details.KeepPasswords,
		AllowedActions:                allowedActions(details),
		SystemEmailTestedSinceRestore: testedSinceRestore(details),
	}
}

// Settings returns the [Settings] as they are now.
func (s *Service) Settings(ctx context.Context) (Settings, error) {
	details, err := s.storage.ReadMaintenanceDetails(ctx)
	if err != nil {
		return Settings{}, err
	}
	return settingsOf(details), nil
}

// SaveSettings saves whether the end of the restore's maintenance leaves
// members' passwords, records actorID as the administrator who chose, and
// returns the settings as they are then. Choosing what is chosen already saves
// and records nothing. It returns [ErrNoPasswordChoice] when there is nothing
// to choose.
func (s *Service) SaveSettings(ctx context.Context, actorID memberid.ID, keepPasswords bool) (Settings, error) {
	var saved Settings
	err := s.storage.UpdateMaintenance(ctx, actorID, func(details Details) (Change, error) {
		if !slices.Contains(allowedActions(details), ActionChoosePasswords) {
			return Change{}, ErrNoPasswordChoice
		}
		var change Change
		if details.KeepPasswords != keepPasswords {
			change = Change{Action: ActionChoosePasswords, KeepPasswords: keepPasswords, At: s.now()}
			details.KeepPasswords = keepPasswords
		}
		saved = settingsOf(details)
		return change, nil
	})
	if err != nil {
		return Settings{}, err
	}
	return saved, nil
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
	err := s.storage.UpdateMaintenance(ctx, actorID, func(details Details) (Change, error) {
		// Under maintenance already: a start must not turn one that a restore
		// started into one started by hand.
		if details.Active {
			return Change{}, nil
		}
		started = true
		return Change{Action: ActionStart, At: s.now()}, nil
	})
	return started, err
}

// End ends maintenance and records actorID, an administrator, as who ended it.
// The first end after a restore also expires every member's password, unless
// passwords are kept, and emails each active account not emailed about the
// restore yet, if system email has passed a test. When amplop is not under
// maintenance, it succeeds and saves and records nothing. It returns
// [ErrSystemEmailNotTested], and changes nothing, when an active member's
// password would expire and system email has passed no test message since the
// restore.
func (s *Service) End(ctx context.Context, actorID memberid.ID) error {
	_, err := s.end(ctx, actorID)
	return err
}

// EndAsOperator ends maintenance as [Service.End] does, for the host operator,
// who is no account, and returns what it did, also with
// [ErrSystemEmailNotTested].
func (s *Service) EndAsOperator(ctx context.Context) (Ending, error) {
	return s.end(ctx, memberid.ID{})
}

// end ends maintenance for actorID and returns what it did.
func (s *Service) end(ctx context.Context, actorID memberid.ID) (Ending, error) {
	var ending Ending
	err := s.storage.UpdateMaintenance(ctx, actorID, func(details Details) (Change, error) {
		// Not under maintenance: there is nothing to save or record.
		if !details.Active {
			return Change{}, nil
		}
		if !slices.Contains(allowedActions(details), ActionEnd) {
			ending = Ending{AdminExpired: details.AdminExpired}
			return Change{}, ErrSystemEmailNotTested
		}
		afterRestore := details.Reason == ReasonRestore
		ending = Ending{Ended: true, AfterRestore: afterRestore}
		change := Change{Action: ActionEnd, At: s.now()}
		if !afterRestore {
			return change, nil
		}
		ending.AdminExpired = details.AdminExpired
		if details.HasMembers {
			ending.MemberPasswords = PasswordsExpired
			if details.KeepPasswords {
				ending.MemberPasswords = PasswordsKept
			}
			change.ExpirePasswords = !details.KeepPasswords
		}
		return change, nil
	})
	return ending, err
}
