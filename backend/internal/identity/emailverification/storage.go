package emailverification

import (
	"context"
	"crypto/sha256"
	"time"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/memberid"
)

// Storage keeps verification links and the accounts' verified state.
type Storage interface {
	// RequestEmailVerification locks the account of the member with
	// memberID, reads its [RequestState] with the times of its links that
	// still count at now, and calls create. If create succeeds, it saves the
	// link create returns for that account and counts it for the span create
	// returns, in the same transaction. The count outlives the link: deleting
	// an account's links, e.g. at a deactivation, does not start its count
	// over. A missing or deactivated account returns account.ErrUserNotFound.
	// An error from create rolls back and is returned unchanged.
	RequestEmailVerification(ctx context.Context, memberID memberid.ID, now time.Time, create func(RequestState) (Link, attemptlimit.Span, error)) error

	// RedeemEmailVerification finds the link with hash, locks its user, reads
	// their [RedeemState], and calls redeem. If redeem succeeds and
	// [RedeemChange.VerifiedAt] is set, it saves it and records an
	// email-verified event at that time, with the user as target and no
	// actor, all in one transaction. A link that is missing,
	// deleted while waiting for the lock, or owned by a deactivated user
	// returns [ErrLinkInvalid]. An error from redeem rolls back and is
	// returned unchanged.
	RedeemEmailVerification(ctx context.Context, hash [sha256.Size]byte, redeem func(RedeemState) (RedeemChange, error)) error

	// DeleteExpiredEmailVerificationLinks deletes up to limit links
	// expiring at or before expiredBy, skipping links another transaction
	// holds, and returns how many it deleted.
	DeleteExpiredEmailVerificationLinks(ctx context.Context, expiredBy time.Time, limit int) (int, error)
}
