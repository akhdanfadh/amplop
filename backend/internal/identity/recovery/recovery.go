// Package recovery is host recovery of an administrator account: [Command]
// replaces its password and removes its old authentication data, for the
// recover-admin command, and [Service] tells every administrator that it
// happened, from the worker.
package recovery

import (
	"errors"
	"time"

	"amplop/internal/identity/util/passwordhash"
)

// ErrForbidden means the account to recover is not an administrator.
var ErrForbidden = errors.New("recovery requires an administrator")

// Change is what [Command.Recover] saves: the new password's hash and
// when the recovery happens, which its audit event records and its notice
// reports.
type Change struct {
	PasswordHash passwordhash.Hash
	At           time.Time
}
