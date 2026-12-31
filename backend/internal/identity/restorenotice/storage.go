package restorenotice

import (
	"context"
	"time"

	"amplop/internal/util/memberid"
)

// Storage is what [Service] reads and writes. The work after a restore saves
// the notices.
type Storage interface {
	// ReadRestoreNotice returns the notice of the user with userID, or nil when
	// the database was not restored since the account was made.
	ReadRestoreNotice(ctx context.Context, userID memberid.ID) (*Notice, error)

	// DismissRestoreNotice marks the user's notice, if there is one, dismissed
	// at dismissedAt, unless it was before.
	DismissRestoreNotice(ctx context.Context, userID memberid.ID, dismissedAt time.Time) error
}
