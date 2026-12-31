package totp

import (
	"context"
	"crypto/sha256"
	"time"
	"uuid"

	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// Storage is what two-factor saves and reads. identitystore implements it.
type Storage interface {
	// ReadTOTPStatus returns metadata, count, and whether the offer is stopped
	// from one snapshot.
	ReadTOTPStatus(ctx context.Context, userID memberid.ID) (StatusRecord, error)

	// UpdateTOTP locks the member, loads the factor and waiting set, calls
	// update, and saves its [Change] in one transaction. An error rolls back
	// every write. A missing or deactivated member returns
	// [account.ErrUserNotFound].
	UpdateTOTP(ctx context.Context, userID memberid.ID, update func(Record) (Change, error)) error

	// CancelTOTP locks the member, checks the current factor, and deletes it,
	// with its waiting set, in one transaction, and returns the status record
	// read last in it. A missing factor is passed to check as nil. A missing or
	// deactivated member returns [account.ErrUserNotFound].
	CancelTOTP(ctx context.Context, userID memberid.ID, check func(*Factor) error) (StatusRecord, error)

	// StopTOTPOffer locks the member, checks that their session with sessionID
	// is still saved, saves at as when they stopped the offer unless a time is
	// saved, and returns the status record read last, in one transaction. A
	// missing or deactivated member returns [account.ErrUserNotFound], an ended
	// session [ErrSessionEnded].
	StopTOTPOffer(ctx context.Context, userID memberid.ID, sessionID uuid.UUID, at time.Time) (StatusRecord, error)

	// DisableTOTP locks the member and loads the factor and remaining backup
	// hashes. If check accepts them it clears a stopped offer, deletes the
	// factor, and with it every backup code, active and waiting, and the
	// attempt with attemptID, in one transaction, and returns the status record
	// read last in it. Sessions remain unchanged. A missing or deactivated
	// member returns [account.ErrUserNotFound].
	DisableTOTP(ctx context.Context, userID memberid.ID, attemptID int64, check func(DisableState) error) (StatusRecord, error)

	// ReserveTOTPAttempt locks the member, calls check with the times of their
	// attempts that still count when span starts, then saves an attempt for
	// span and returns its ID. A check error is returned unchanged and saves
	// nothing, and an attempt whose commit got no answer, e.g. because the
	// request ended, is given back. A missing member returns
	// [account.ErrUserNotFound]; a deactivated one still reserves.
	ReserveTOTPAttempt(ctx context.Context, userID memberid.ID, span attemptlimit.Span, check func(earlier []time.Time) error) (int64, error)

	// GiveBackTOTPAttempt deletes the attempt with id, which was no guess, also
	// when ctx has ended. A missing one is harmless.
	GiveBackTOTPAttempt(ctx context.Context, id int64) error

	// DeleteExpiredTOTPWaitingCodes deletes up to limit waiting backup-code
	// sets of any member that expired at or before expiredBy, and returns how
	// many. It skips sets another transaction holds.
	DeleteExpiredTOTPWaitingCodes(ctx context.Context, expiredBy time.Time, limit int) (int, error)

	// ListTOTPFactors returns every member's saved factor.
	ListTOTPFactors(ctx context.Context) ([]MemberFactor, error)

	// ListTOTPWaitingCopies returns every sealed display copy of backup
	// codes that still wait at now.
	ListTOTPWaitingCopies(ctx context.Context, now time.Time) ([]MemberCopy, error)
}

// Factor is the encrypted factor, the last accepted step, and when and by
// which session its enrollment started, saved by storage.
type Factor struct {
	Secret      encryption.Sealed // the authenticator's secret
	ConfirmedAt *time.Time
	LastStep    int64
	StartedAt   time.Time
	SessionID   uuid.UUID // the session that started the enrollment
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

// Change is one write to a member's factor. Storage applies, in this order,
// each field that is set, all in one transaction.
type Change struct {
	// Factor, when set, saves the factor.
	Factor *Factor
	// DeleteWaiting deletes the waiting set.
	DeleteWaiting bool
	// Waiting, when set, saves the waiting set, replacing any.
	Waiting *Waiting
	// BackupHashes, when not nil, replaces every active backup code.
	BackupHashes []passwordhash.Hash
	// ClearAttempts deletes every counted code attempt of the member.
	ClearAttempts bool
	// AttemptID, when not zero, removes the member's accepted attempt.
	AttemptID int64
}

// StatusRecord is what a member's two-factor status is made from, without
// secrets or hashes. StartedAt is nil without a saved factor, and SessionID
// is then zero. WaitingExpiresAt is nil when no set waits.
type StatusRecord struct {
	ConfirmedAt      *time.Time
	StartedAt        *time.Time
	SessionID        uuid.UUID
	BackupCodesLeft  int
	WaitingExpiresAt *time.Time
	OfferStopped     bool
}

// DisableState is loaded with the member locked.
type DisableState struct {
	Factor       *Factor
	BackupHashes []passwordhash.Hash
}
