package messagecontent

import (
	"context"
	"time"
	"uuid"

	"amplop/internal/mail/mailsync"
	"amplop/internal/util/memberid"
)

// Message is where a member's message lives: its account and the
// provider's ID for it.
type Message struct {
	ID         uuid.UUID
	AccountID  int64
	ProviderID string
}

// DueFilter is which messages without parts the background fetch takes:
// amplop's policy, which storage applies.
type DueFilter struct {
	// Since leaves out messages received before it, by the provider's own
	// timestamp.
	Since time.Time
	// FailedSince leaves out messages whose fetch failed for good at or
	// after it.
	FailedSince time.Time
	// ExcludedRoles leaves out messages in a mailbox with any of these
	// roles.
	ExcludedRoles []mailsync.Role
}

// Storage keeps the part rows that describe each message's stored
// content, and finds messages.
type Storage interface {
	// MemberMessage returns user userID's message messageID, or
	// [ErrMessageNotFound] when none of the user's accounts has it.
	MemberMessage(ctx context.Context, userID memberid.ID, messageID uuid.UUID) (Message, error)
	// MessageParts returns the part tree of account accountID's message
	// messageID, and false when it has none, or no such message.
	MessageParts(ctx context.Context, accountID int64, messageID uuid.UUID) (Part, bool, error)
	// SaveMessageParts saves root, each part with its [Part.BlobID], as the
	// part tree of account accountID's message messageID, unless the
	// message has parts already, which it keeps. It reports whether it
	// saved, and returns [ErrMessageNotFound] when the account has no such
	// message. In one transaction, it 1. locks the account's sync state, so
	// a sync write that deletes the message runs before it or after it;
	// 2. checks that the message exists and has no parts; 3. inserts the
	// parts; 4. saves the job that indexes the message's body for search,
	// also when 2 found parts, as their content may just have been stored
	// again.
	SaveMessageParts(ctx context.Context, accountID int64, messageID uuid.UUID, root Part) (bool, error)
	// SavePartBlob names blobID as the content of the part at path of
	// account accountID's message messageID, unless the part names a blob
	// already, which it keeps, and returns the blob ID the part names. It
	// returns [ErrMessageNotFound] when the account is gone, and
	// [ErrPartNotFound] when its message has no part there. In one
	// transaction, it 1. locks the account's sync state, as
	// [Storage.SaveMessageParts] does; 2. names the blob; 3. when the part
	// is a text part and now names blobID, saves the job that indexes the
	// message's body for search, also when it named blobID before, as its
	// content may just have been stored again.
	SavePartBlob(ctx context.Context, accountID int64, messageID uuid.UUID, path []int, blobID uuid.UUID) (uuid.UUID, error)
	// AccountsWithDueBodies returns, in ID order, the accounts whose member
	// is active, which need no reconnect, whose full sync is complete, and
	// for which [Storage.MessagesNeedingBodies] lists at least one message
	// for filter.
	AccountsWithDueBodies(ctx context.Context, filter DueFilter) ([]int64, error)
	// MessagesNeedingBodies returns up to limit of account accountID's
	// messages without parts that filter keeps, newest first.
	MessagesNeedingBodies(ctx context.Context, accountID int64, filter DueFilter, limit int) ([]Message, error)
	// NamesContent reports whether any part names a blob.
	NamesContent(ctx context.Context) (bool, error)
	// UnusedBlobs returns those of ids that no part names.
	UnusedBlobs(ctx context.Context, ids []uuid.UUID) ([]uuid.UUID, error)
}
