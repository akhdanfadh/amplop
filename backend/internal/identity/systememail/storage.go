package systememail

import (
	"context"
	"time"
	"uuid"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// Storage keeps the one configuration row, a copy of each one a save replaced
// until the job that tells the administrators has ended, and the counted test
// messages.
type Storage interface {
	// ReadSystemEmail returns the saved record, nil when none is saved.
	ReadSystemEmail(ctx context.Context) (*Record, error)

	// UpdateSystemEmail serializes writers, loads the record (nil if absent),
	// calls update, saves the record it returns, and records that actorID
	// saved the settings at its time, all in one transaction. The event holds
	// no setting values. The same transaction copies the settings it replaces,
	// if any, and saves the job that tells the administrators of the change. It
	// returns the record as saved, as ReadSystemEmail would.
	// An error from update rolls back and is returned unchanged. When the
	// actor's session with sessionID has ended by the time it is this writer's
	// turn, it saves nothing and returns [ErrSessionEnded].
	UpdateSystemEmail(ctx context.Context, actorID memberid.ID, sessionID uuid.UUID, update func(*Record) (Change, error)) (Record, error)

	// UpdateSystemEmailTestedAt saves testedAt as the tested time, without an
	// audit event, if the settings still have revision; otherwise it changes
	// nothing.
	UpdateSystemEmailTestedAt(ctx context.Context, revision int64, testedAt *time.Time) error

	// ReserveTestMessage counts one test message of the administrator with
	// actorID for the span check returns, given the times of those that still
	// count at now, whoever sent them. Calls take turns. An error from check is
	// returned unchanged and saves nothing. When the actor's session with
	// sessionID has ended by the time it is this call's turn, it saves nothing
	// and returns [ErrSessionEnded].
	ReserveTestMessage(ctx context.Context, actorID memberid.ID, sessionID uuid.UUID, now time.Time, check func(earlier []time.Time) (attemptlimit.Span, error)) error

	// ReadSystemEmailChangeNotice returns what the change notice of the
	// replacement with replacementID needs for the user with recipientID,
	// when the user with actorID saved the change.
	ReadSystemEmailChangeNotice(ctx context.Context, replacementID int64, actorID, recipientID memberid.ID) (ChangeNoticeState, error)

	// ListActiveAdministrators returns the IDs of the administrators that are
	// not deactivated, oldest first.
	ListActiveAdministrators(ctx context.Context) ([]memberid.ID, error)

	// ListSystemEmailReplacementPasswords returns the password of every kept
	// replacement that has one, oldest first.
	ListSystemEmailReplacementPasswords(ctx context.Context) ([]ReplacedPassword, error)

	// DeleteSystemEmailReplacement deletes the replacement with
	// replacementID; deleting one already gone changes nothing.
	DeleteSystemEmailReplacement(ctx context.Context, replacementID int64) error
}
