package registration

import (
	"context"
	"crypto/sha256"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/util/memberid"
)

// Storage keeps the registration state, the requests, and the links.
type Storage interface {
	// ReadRegistration returns the saved [Record], without a lock.
	ReadRegistration(ctx context.Context) (Record, error)

	// UpdateRegistration takes the lock every registration request
	// shares, then locks the state, reads the [Record], and calls update.
	// It saves the [Change] update returns, records that actorID opened or
	// closed registration at its time, and on a close deletes every
	// registration attempt and link, all in one transaction, and returns
	// the saved Record. A zero Change saves and records nothing and
	// returns the Record read. An error from update rolls back and is
	// returned unchanged.
	UpdateRegistration(ctx context.Context, actorID memberid.ID, update func(Record) (Change, error)) (Record, error)

	// RequestRegistration serializes every registration request, reads the
	// [RequestState] for email with the attempts made after since, and
	// calls create. If create succeeds, it records the attempt and saves
	// the link, both in one transaction. An error from create rolls back
	// and is returned unchanged.
	RequestRegistration(ctx context.Context, email string, since time.Time, create func(RequestState) (RequestChange, error)) error

	// ReadCompletion returns the [CompleteState] for the link with hash and
	// for email, without a lock.
	ReadCompletion(ctx context.Context, hash [sha256.Size]byte, email string) (CompleteState, error)

	// CompleteRegistration locks the registration state, reads the
	// [CompleteState] for the link with hash and for email, and calls
	// create. If create succeeds, it creates a member with email and the
	// change, and records a member-registered event at the change's time,
	// all in one transaction, and returns the member. An error from create
	// rolls back and is returned unchanged.
	CompleteRegistration(ctx context.Context, hash [sha256.Size]byte, email string, create func(CompleteState) (CompleteChange, error)) (account.User, error)

	// DeleteExpiredRegistrationLinks deletes up to limit links expiring at
	// or before expiredBy, skipping links another transaction holds, and
	// returns how many it deleted.
	DeleteExpiredRegistrationLinks(ctx context.Context, expiredBy time.Time, limit int) (int, error)

	// DeleteOldRegistrationAttempts deletes up to limit attempts created at
	// or before since, skipping attempts another transaction holds, and
	// returns how many it deleted.
	DeleteOldRegistrationAttempts(ctx context.Context, since time.Time, limit int) (int, error)
}
