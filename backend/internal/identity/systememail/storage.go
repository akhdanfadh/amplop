package systememail

import (
	"context"
	"time"

	"amplop/internal/util/memberid"
)

// Storage keeps the one configuration row.
type Storage interface {
	// ReadSystemEmail returns the saved record, nil when none is saved.
	ReadSystemEmail(ctx context.Context) (*Record, error)

	// UpdateSystemEmail serializes writers, loads the record (nil if absent),
	// calls update, saves the record it returns, and records that actorID
	// saved the settings at its time, all in one transaction. The event holds
	// no setting values.
	// An error from update rolls back and is returned unchanged.
	UpdateSystemEmail(ctx context.Context, actorID memberid.ID, update func(*Record) (Change, error)) error

	// UpdateSystemEmailTestedAt saves testedAt as the tested time, without an
	// audit event, if the settings still have revision; otherwise it changes
	// nothing.
	UpdateSystemEmailTestedAt(ctx context.Context, revision int64, testedAt *time.Time) error
}
