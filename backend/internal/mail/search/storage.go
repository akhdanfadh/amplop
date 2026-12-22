package search

import (
	"context"
	"time"
	"uuid"

	"amplop/internal/mail/conversation"
	"amplop/internal/mail/mailsync"
	"amplop/internal/util/memberid"
)

// SearchStorage reads what a search shows, and where it looks.
type SearchStorage interface {
	// OwnsAccount reports whether member owner has connected account
	// accountID.
	OwnsAccount(ctx context.Context, owner memberid.ID, accountID int64) (bool, error)

	// RoleMailboxes returns the IDs of owner's mailboxes that have a role,
	// in every account, by role.
	RoleMailboxes(ctx context.Context, owner memberid.ID) (map[mailsync.Role][]uuid.UUID, error)

	// LabelIDs returns those of ids that are owner's labels, mailboxes of
	// theirs with no role that they made, in any order.
	LabelIDs(ctx context.Context, owner memberid.ID, ids []uuid.UUID) ([]uuid.UUID, error)

	// FoundMessages returns owner's messages among ids, each with its
	// conversation, in any order. An ID owner has no such message with,
	// e.g. one deleted since, or a draft alone in its thread, is left out.
	FoundMessages(ctx context.Context, owner memberid.ID, ids []uuid.UUID) ([]Stored, error)
}

// IndexStorage reads what documents are made of.
type IndexStorage interface {
	// IndexSources returns owner's messages among ids, in any order. An ID
	// owner has no message with, e.g. one deleted since, is left out.
	IndexSources(ctx context.Context, owner memberid.ID, ids []uuid.UUID) ([]Source, error)
}

// RebuildStorage reads what a rebuild compares members' indexes with.
type RebuildStorage interface {
	// UserIDs returns the ID of every member, with mail or not.
	UserIDs(ctx context.Context) ([]memberid.ID, error)

	// UserExists reports whether member owner exists.
	UserExists(ctx context.Context, owner memberid.ID) (bool, error)

	// MessageIDs returns the IDs of all of owner's messages, in any order.
	MessageIDs(ctx context.Context, owner memberid.ID) ([]uuid.UUID, error)
}

// Stored is a message a search found, as storage holds it now, with what
// decides whether a place shows it: the roles of the mailboxes it is in,
// and its conversation as lists show it.
type Stored struct {
	Message      Message
	Roles        []mailsync.Role
	Conversation conversation.Conversation
}

// Source is what storage holds of one message for its document.
type Source struct {
	ID           uuid.UUID
	AccountID    int64
	ThreadID     string // the provider's thread ID
	InternalDate time.Time
	Subject      string
	From         []mailsync.Address
	To           []mailsync.Address
	CC           []mailsync.Address
	MailboxIDs   []uuid.UUID // amplop's IDs of the mailboxes it is in
	// ConversationMailboxIDs and ConversationFlagged are its
	// conversation's places and star, as [Document]'s fields of those
	// names hold them.
	ConversationMailboxIDs []uuid.UUID
	ConversationFlagged    bool
	// HasParts is whether content storage keeps the message's parts, so
	// its body has text to read.
	HasParts bool
}
