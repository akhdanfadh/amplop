package restorenotice

import (
	"context"
	"time"

	"amplop/internal/identity/systememail"
	"amplop/internal/util/memberid"
)

// Storage is what [Service] reads and writes. The work after a restore saves
// the notices, with an email to each administrator; the end of maintenance
// saves the others' emails.
type Storage interface {
	// ReadSystemEmail returns the system email settings, or nil when none are
	// saved.
	ReadSystemEmail(ctx context.Context) (*systememail.Record, error)

	// EnqueueRestoreEmails saves an email about the last restore to each active
	// account that has none sent or on its way; until the maintenance the
	// restore started has ended, to the administrators alone. It saves none
	// while [CheckSettings] refuses the system email settings.
	EnqueueRestoreEmails(ctx context.Context) error

	// ReadRestoreNotice returns the notice of the user with userID, or nil when
	// the database was not restored since the account was made.
	ReadRestoreNotice(ctx context.Context, userID memberid.ID) (*Notice, error)

	// ListRestoreEmails returns when the last restore was recorded and the
	// active accounts whose email about it is not sent, or the zero value when
	// the database was never restored. Until the maintenance the restore
	// started has ended, Unsent holds the administrators alone. It leaves
	// AllowedActions empty, for [Service.Emails] to fill.
	ListRestoreEmails(ctx context.Context) (Emails, error)

	// DismissRestoreNotice marks the user's notice, if there is one, dismissed
	// at dismissedAt, unless it was before.
	DismissRestoreNotice(ctx context.Context, userID memberid.ID, dismissedAt time.Time) error

	// ReadRestoreEmail returns the email that waits for the user with userID,
	// or nil when none does, or the account is deactivated or gone.
	ReadRestoreEmail(ctx context.Context, userID memberid.ID) (*Email, error)

	// EndRestoreEmail records end for the email that waits for the user. It
	// changes nothing when none does.
	EndRestoreEmail(ctx context.Context, userID memberid.ID, end EmailEnd) error
}
