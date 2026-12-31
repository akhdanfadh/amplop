package recovery

import (
	"context"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/util/memberid"
)

// Storage is what recovery reads and writes, for [Command] and [Service].
type Storage interface {
	// ReadCredentials returns the account with email, as
	// [emailaddress.Parse] returns it, or [account.ErrUserNotFound].
	ReadCredentials(ctx context.Context, email string) (account.Credentials, error)

	// UpdateRecovery locks the user before calling update. It saves the
	// returned hash and ends the password's expiry, clears a stopped two-factor
	// offer and authentication data (the sessions last, because they take their
	// connect states along, which come later in the lock order), records an audit
	// event at the returned time, and saves the recovery notice for the worker,
	// atomically.
	//
	// With [Options.RemoveSystemEmail] it first takes the lock test messages are
	// counted under, then the one a system email save takes, and in the same
	// transaction removes the saved settings, the counted test messages, and
	// every account's reset links. It returns the settings it removed, and
	// records an audit event for them, or returns nil when none were saved.
	UpdateRecovery(ctx context.Context, userID memberid.ID, options Options, update func(account.User) (Change, error)) (*RemovedSystemEmail, error)

	// ReadSystemEmail returns the saved system email settings, nil when
	// none are saved.
	ReadSystemEmail(ctx context.Context) (*systememail.Record, error)

	// ReadRecoveryNotice returns the [NoticeState] of the notice to the
	// user with recipientID about the one with recoveredID, who may be the
	// same. A missing recipient returns [account.ErrUserNotFound].
	ReadRecoveryNotice(ctx context.Context, recoveredID, recipientID memberid.ID) (NoticeState, error)

	// ListActiveAdministrators returns the IDs of the administrators that
	// are not deactivated, oldest first.
	ListActiveAdministrators(ctx context.Context) ([]memberid.ID, error)
}
