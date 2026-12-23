package totp

import (
	"context"
	"crypto/sha256"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// Storage is what two-factor saves and reads. identitystore implements it.
type Storage interface {
	// ReadTOTPStatus returns metadata and count from one snapshot, nil if absent.
	ReadTOTPStatus(ctx context.Context, userID memberid.ID) (*StatusRecord, error)

	// UpdateTOTP locks the member, loads the factor and waiting set, calls
	// update, and saves its [Change] in one transaction. An error rolls back
	// every write. A missing or deactivated member returns
	// [account.ErrUserNotFound].
	UpdateTOTP(ctx context.Context, userID memberid.ID, update func(Record) (Change, error)) error

	// CancelTOTP locks the member, checks the current factor, and deletes it,
	// with its waiting set, in one transaction. A missing factor is passed to
	// check as nil. A missing or deactivated member returns
	// [account.ErrUserNotFound].
	CancelTOTP(ctx context.Context, userID memberid.ID, check func(*Factor) error) error

	// DisableTOTP locks the member and loads role, factor, and remaining
	// backup hashes. If check accepts them it deletes the factor, and with it
	// every backup code, active and waiting, and the attempt with attemptID,
	// in one transaction. Sessions remain unchanged. A missing or deactivated
	// member returns [account.ErrUserNotFound].
	DisableTOTP(ctx context.Context, userID memberid.ID, attemptID int64, check func(DisableState) error) error

	// ReserveTOTPAttempt locks the member, removes their attempts made at or
	// before cutoff, calls check with the times of the rest, then saves an
	// attempt made at at and returns its ID. A check error rolls back the
	// writes and saves nothing. A missing member returns
	// [account.ErrUserNotFound]; a deactivated one still reserves.
	ReserveTOTPAttempt(ctx context.Context, userID memberid.ID, at, cutoff time.Time, check func(earlier []time.Time) error) (int64, error)

	// DeleteTOTPAttempt removes an attempt by ID. A missing row is harmless.
	DeleteTOTPAttempt(ctx context.Context, id int64) error
}

// Factor is the encrypted factor, the last accepted step, and when its enrollment
// started, saved by storage.
type Factor struct {
	Secret      encryption.Sealed // the authenticator's secret
	ConfirmedAt *time.Time
	LastStep    int64
	StartedAt   time.Time
}

// Waiting is a backup-code set that waits for the member to say they saved
// it: the hashes that become active, the hash of the one-time token that
// activates it, and a display copy.
type Waiting struct {
	Hashes []passwordhash.Hash
	// Copy is the codes sealed for display, for an enrollment's set only;
	// a replacement set's is the zero value.
	Copy      encryption.Sealed
	TokenHash [sha256.Size]byte
	ExpiresAt time.Time
}

// Record is a member's factor and waiting set, loaded with their row locked.
// Either can be nil.
type Record struct {
	Factor  *Factor
	Waiting *Waiting
}

// WaitingWrite is what a [Change] does to the waiting backup-code set.
type WaitingWrite int

const (
	// KeepWaiting leaves the waiting set as it is.
	KeepWaiting WaitingWrite = iota
	// DeleteWaiting deletes the waiting set.
	DeleteWaiting
	// SaveWaiting saves [Change.Waiting], replacing any waiting set.
	SaveWaiting
)

// Change is one write to a member's factor. Storage applies, in this order,
// each field that is set, all in one transaction.
type Change struct {
	// Factor, when set, saves the factor.
	Factor *Factor
	// WaitingWrite keeps, deletes, or saves the waiting set; Waiting is the
	// set [SaveWaiting] saves and is nil otherwise.
	WaitingWrite WaitingWrite
	Waiting      *Waiting
	// BackupHashes, when not nil, replaces every active backup code.
	BackupHashes []passwordhash.Hash
	// AttemptID, when not zero, removes the member's accepted attempt.
	AttemptID int64
}

// StatusRecord contains stored display metadata, without secrets or hashes.
// WaitingExpiresAt is nil when no set waits.
type StatusRecord struct {
	ConfirmedAt      *time.Time
	StartedAt        time.Time
	BackupCodesLeft  int
	WaitingExpiresAt *time.Time
}

// DisableState is loaded with the member locked, including the current role.
type DisableState struct {
	Role         account.Role
	Factor       *Factor
	BackupHashes []passwordhash.Hash
}
