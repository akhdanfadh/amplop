// Package recovery is host recovery of an administrator account: [Command]
// replaces its password and removes its old authentication data, for the
// recover-admin command, and [Notices] tells every administrator that it
// happened, from the worker.
package recovery

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
)

// ErrForbidden means the account to recover is not an administrator.
var ErrForbidden = errors.New("recovery requires an administrator")

// Change is what [Command.Recover] saves: the new password's hash and
// when the recovery happens, which its audit event records and its notice
// reports.
type Change struct {
	PasswordHash string
	At           time.Time
}

type recoveryStore interface {
	ReadCredentials(ctx context.Context, email string) (account.Credentials, error)

	// UpdateRecovery locks the user before calling update. It saves the
	// returned hash, clears authentication data, records an audit event at
	// the returned time, and saves the recovery notice for the worker,
	// atomically.
	UpdateRecovery(ctx context.Context, userID int64, update func(account.User) (Change, error)) error

	// ReadSystemEmail returns the saved system email settings, nil when
	// none are saved.
	ReadSystemEmail(ctx context.Context) (*systememail.Record, error)
}
