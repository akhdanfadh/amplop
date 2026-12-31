package passwordreset

import (
	"context"
	"crypto/sha256"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// Storage keeps reset attempts and links, and reads and changes the
// accounts they act on.
type Storage interface {
	// RecordPasswordResetRequest serializes the requests of client, an
	// IPv4 address or an IPv6 /64 written as a prefix, and calls check with
	// the times of client's requests that still count at now. If check
	// succeeds, it records an attempt from client for the span check returns,
	// looks up the ID of the account with email, if any, and saves the job
	// that sends that account a link, all in one transaction and the same
	// work for every email. An error from check rolls back and is returned
	// unchanged.
	RecordPasswordResetRequest(ctx context.Context, client, email string, now time.Time, check func([]time.Time) (attemptlimit.Span, error)) error

	// CreatePasswordResetLink locks the account with userID, reads the
	// [LinkState] with the times of its links that still count at now, and
	// calls create. It saves the link create returns for the locked account
	// and counts it for the span create returns, all in one transaction. It
	// returns [account.ErrUserNotFound] for a missing or deactivated account.
	// An error from create rolls back and is returned unchanged.
	CreatePasswordResetLink(ctx context.Context, userID memberid.ID, now time.Time, create func(LinkState) (Link, attemptlimit.Span, error)) error

	// ReadPasswordReset returns the [CompleteState] for the link with hash,
	// without a lock, or [ErrLinkInvalid] when no link has hash.
	ReadPasswordReset(ctx context.Context, hash [sha256.Size]byte) (CompleteState, error)

	// CompletePasswordReset locks the user of the link with hash, reads the
	// [CompleteState] for that link, and calls complete. If complete succeeds, it
	// saves the change's password hash and ends the password's expiry, clears a
	// stopped two-factor offer, deletes a TOTP enrollment still within its time at
	// the change's time, backup codes that wait to be saved, the user's reset
	// links, the sign-in attempts counted for their email, their sign-in
	// challenges, and then all their sessions, records a password-reset event at
	// the change's time with the user as target and no actor, and saves the job
	// that tells the user their password changed then, all in one transaction, and
	// returns the user. The sessions go last, because they take their connect
	// states along, which come later in the lock order. A confirmed factor and its
	// active backup codes stay, and so does an expired enrollment. It returns
	// [ErrLinkInvalid] when no link has hash. An error from complete rolls back
	// and is returned unchanged.
	CompletePasswordReset(ctx context.Context, hash [sha256.Size]byte, complete func(CompleteState) (CompleteChange, error)) (account.User, error)

	// ReadPasswordChangedNotice returns the [NoticeState] of the user with
	// userID, or [account.ErrUserNotFound] when that user is gone.
	ReadPasswordChangedNotice(ctx context.Context, userID memberid.ID) (NoticeState, error)

	// DeleteExpiredPasswordResetLinks deletes up to limit links expiring at
	// or before expiredBy, skipping links another transaction holds, and
	// returns how many it deleted.
	DeleteExpiredPasswordResetLinks(ctx context.Context, expiredBy time.Time, limit int) (int, error)
}
