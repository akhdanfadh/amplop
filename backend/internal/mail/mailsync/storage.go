package mailsync

import (
	"context"
	"time"
	"uuid"

	"amplop/internal/util/memberid"
)

// Storage keeps synchronized mail.
type Storage interface {
	// UpdateSyncedMail locks accountID's sync state, calls update with it, and
	// writes the [Change] update returns, in one transaction: the mailboxes, then
	// the deletes, the saves, the updates, the earlier generations' deletes,
	// the job that deletes the deleted messages' stored content, the job that
	// brings every message it saved, updated, or deleted up to date in the
	// search index, and last the state. It returns what it wrote,
	// [ErrNotFound] when the account has no sync state, and [ErrUnknownMailbox]
	// when a saved or updated message names a mailbox the account does not have
	// after the change's mailboxes. On any error it writes nothing; an error
	// from update is returned unchanged.
	UpdateSyncedMail(ctx context.Context, accountID int64, update func(SyncState) (Change, error)) (Written, error)
	// SyncState returns accountID's sync state, or [ErrNotFound] when it has
	// none.
	SyncState(ctx context.Context, accountID int64) (SyncState, error)
	// OldestMessage returns when the provider received accountID's oldest
	// message, and false when it has none.
	OldestMessage(ctx context.Context, accountID int64) (time.Time, bool, error)
	// DueSyncs returns the accounts whose provider work may run, i.e. whose
	// member is active and which need no reconnect, and that are complete,
	// waiting, running, or failed at or before failedBefore.
	DueSyncs(ctx context.Context, failedBefore time.Time) ([]DueSync, error)
	// ConfirmSynced records confirmed's time as its account's
	// [SyncState.LastSyncedAt], where the account is still complete at
	// [Confirmed.Position] with no failure and the time moves forward, so a
	// sync that finished meanwhile keeps its own. It locks that one row
	// alone.
	ConfirmSynced(ctx context.Context, confirmed Confirmed) error
	// MarkBodyFailed records at as when fetching the content of accountID's
	// message messageID last failed for good, writing that one row alone,
	// without the sync state's lock. It changes nothing when the account
	// has no such message.
	MarkBodyFailed(ctx context.Context, accountID int64, messageID uuid.UUID, at time.Time) error
	// Report returns account accountID's report, or [ErrNotFound] when it
	// has no sync state.
	Report(ctx context.Context, accountID int64) (Report, error)
	// MemberReports returns the reports of memberID's accounts that have a
	// sync state.
	MemberReports(ctx context.Context, memberID memberid.ID) ([]Report, error)
	// RequestSync, in one transaction: 1. locks userID's account
	// accountID's sync state; 2. calls request with what it finds; 3.
	// records the time request returns as [Report.RequestedAt]; and 4.
	// saves the account's sync run, unless one is already queued or
	// running, which keeps its place. It returns the account's report
	// after, and [ErrNotFound] when userID has no account accountID. An
	// error from request is returned unchanged, and nothing is written.
	RequestSync(ctx context.Context, userID memberid.ID, accountID int64, request func(SyncRequest) (time.Time, error)) (Report, error)
}
