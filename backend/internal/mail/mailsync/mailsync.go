// Package mailsync keeps amplop's copy of each connected account's mail
// metadata and mailboxes equal to its provider's.
package mailsync

import (
	"errors"
	"log/slog"
	"time"
	"uuid"

	"golang.org/x/sync/singleflight"

	"amplop/internal/mail/connectedaccount"
)

var (
	// ErrNotFound means the account has no sync state: it was disconnected,
	// or never connected.
	ErrNotFound = errors.New("synchronized account not found")
	// ErrUnknownMailbox means a saved message names a mailbox the account
	// does not have, e.g. a Gmail label made since the mailboxes were last
	// listed. Nothing was written; listing the mailboxes again mends it.
	// It also wraps the error of that list when it failed; nothing was
	// written then either.
	ErrUnknownMailbox = errors.New("message names a mailbox the account does not have")
	// ErrSuperseded means the account's sync state no longer belongs to
	// the sync that asked: a newer full sync started, or this sync, full or
	// poll, already ended.
	ErrSuperseded = errors.New("the account's sync is no longer this one")
)

// Role is the purpose of a special mailbox, whatever its name: an attribute of
// IANA's IMAP Mailbox Name Attributes registry that JMAP uses as a role,
// lowercased (RFC 8621 section 2; RFC 6154, RFC 8457, RFC 9979). The empty role
// is the member's own mailbox, or one the provider made for no listed purpose.
type Role string

// The roles amplop knows: none, then the registry's values, with a comment
// where a role's name does not say what it holds.
const (
	RoleNone      Role = ""
	RoleAll       Role = "all"     // every message, perhaps but junk and trash, e.g. a server's All Mail folder
	RoleArchive   Role = "archive" // a folder for archived mail; Gmail archives by leaving the inbox
	RoleDrafts    Role = "drafts"
	RoleFlagged   Role = "flagged"   // a folder of flagged messages, which IMAP servers may show
	RoleImportant Role = "important" // what the provider judged important, e.g. Gmail's IMPORTANT
	RoleInbox     Role = "inbox"
	RoleJunk      Role = "junk"      // spam
	RoleMemos     Role = "memos"     // the member's notes on other messages, stored as messages
	RoleScheduled Role = "scheduled" // messages waiting to be sent later
	RoleSent      Role = "sent"
	RoleSnoozed   Role = "snoozed" // messages hidden until a time the member chose
	RoleTrash     Role = "trash"
)

// Mailbox is one of an account's mailboxes: a Gmail label, or later a folder.
type Mailbox struct {
	// ProviderID is the provider's ID for it, e.g. Gmail's label ID, which
	// [Message.MailboxProviderIDs] lists.
	ProviderID string
	// Name is its own name, e.g. Projects for a Gmail label Work/Projects
	// under Work; a mailbox at the top keeps the provider's whole name.
	Name string
	// ProviderParentID is the provider's ID of the mailbox it nests under,
	// empty at the top. Each provider says nesting its own way, so the
	// features that read mail never parse names.
	ProviderParentID string
	Role             Role
	// MadeBy is who made it, which decides with Role whether it is a label
	// ([Mailbox.IsLabel]).
	MadeBy Maker
}

// IsLabel reports whether m is one of the member's labels: a mailbox with
// no role that the member made. The store computes the same for a saved
// mailbox, as mailboxes.is_label.
func (m Mailbox) IsLabel() bool {
	return m.Role == RoleNone && m.MadeBy == MadeByMember
}

// Maker is who made a mailbox.
type Maker string

const (
	// MadeByProvider is a mailbox the provider made for its own purpose,
	// e.g. Gmail's INBOX or CATEGORY_SOCIAL, or Outlook's well-known
	// folders.
	MadeByProvider Maker = "provider"
	// MadeByMember is a mailbox the member made, e.g. a Gmail label of
	// their own, or any IMAP folder.
	MadeByMember Maker = "member"
)

// Address is one entry of an address header: a display name, which may be
// empty, and the address. An entry that was not an address keeps its
// decoded text as the name and an empty address.
type Address struct {
	Name    string
	Address string
}

// Message is the metadata of one provider message as amplop keeps it.
type Message struct {
	// ID is amplop's own, random, given when the message is first saved.
	ID        uuid.UUID
	AccountID int64
	// ProviderID is the provider's ID for the message, e.g. Gmail's
	// message ID, unique within the account.
	ProviderID string
	// ThreadID is the provider's ID for its conversation, e.g. Gmail's thread ID.
	ThreadID string
	// InternalDate is the provider's own timestamp, which the window counts
	// from: for Gmail, when Google accepted received mail, which the Date
	// header cannot fake, though imported mail may take its Date.
	InternalDate time.Time
	Subject      string
	From         []Address
	ReplyTo      []Address
	To           []Address
	CC           []Address
	// Preview is the provider's plain-text excerpt of the body, e.g.
	// Gmail's snippet.
	Preview string
	// Seen is whether the member has read it.
	Seen bool
	// Flagged is whether the member starred it.
	Flagged bool
	// MailboxProviderIDs are the [Mailbox.ProviderID]s of the mailboxes it
	// is in, perhaps none. An archived Gmail message is in no mailbox with
	// [RoleInbox] but keeps its other labels.
	MailboxProviderIDs []string
	// Version is the provider's change number this state was read at,
	// which grows with every change, e.g. Gmail's historyId; never 0.
	Version uint64
	// MessageID is the Message-ID header's msg-id, with its angle brackets;
	// empty when the header is missing.
	MessageID string
	// InReplyTo and References are the msg-ids of those headers, in order,
	// each with its angle brackets; a reply threads with them and
	// [Message.MessageID].
	InReplyTo  []string
	References []string
}

// Fetched is the metadata of the messages [Connector.Messages] asked for.
type Fetched struct {
	// Messages are the ones the provider still has, in the order asked,
	// without a [Message.ID] or [Message.AccountID].
	Messages []Message
	// Gone are the ProviderIDs of the ones it no longer has.
	Gone []string
}

// Status is where an account's full sync stands, as the member sees it.
type Status string

const (
	// StatusWaiting means a full sync is saved but has not started.
	StatusWaiting Status = "waiting"
	// StatusRunning means a full sync is copying messages.
	StatusRunning Status = "running"
	// StatusComplete means the last full sync finished; polls keep the
	// copy current.
	StatusComplete Status = "complete"
	// StatusFailed means the last full sync stopped on [SyncState.Failure].
	StatusFailed Status = "failed"
)

// Failure is why the last sync, full or poll, failed.
type Failure string

const (
	// FailureProvider means the provider kept failing past the retries.
	FailureProvider Failure = "provider"
	// FailureTokenUnreadable means the saved refresh token no longer opens,
	// e.g. after a lost encryption key.
	FailureTokenUnreadable Failure = "token-unreadable"
	// FailureInternal means amplop failed for any other reason.
	FailureInternal Failure = "internal"
)

// SyncState is where an account's synchronization stands.
type SyncState struct {
	AccountID int64
	Status    Status
	// Position is where the account stood at the provider when last read,
	// which the next poll asks for changes since: text the [Connector]
	// reads, e.g. Gmail's history ID; on an account the seeding tool made,
	// the tool's own progress. Empty before a full sync records one.
	Position string
	// Generation numbers the account's full syncs from 1; 0 before the first
	// starts. Each message records the generation that last saved it.
	Generation int
	// Failure is why the last sync, full or poll, failed; empty once one
	// succeeds. Never empty when [SyncState.Status] is [StatusFailed]; a
	// complete account keeps a failed poll's.
	Failure Failure
	// FailedAt is when [SyncState.Failure] happened; nil exactly when it is
	// empty.
	FailedAt *time.Time
	// LastSyncedAt is when amplop last confirmed its copy matched the
	// provider: when a sync, full or poll, last finished, or a probe found
	// the position unchanged; nil before the first.
	LastSyncedAt *time.Time
}

// Change is what one synchronization step writes, all in one transaction.
type Change struct {
	// State replaces the account's sync state; its [SyncState.AccountID]
	// is ignored.
	State SyncState
	// Mailboxes, when not nil, are all of the account's mailboxes: each is
	// added or updated by [Mailbox.ProviderID], and one no longer listed is
	// deleted, leaving its messages in their other mailboxes.
	Mailboxes []Mailbox
	// Saved are messages to add, or to update when the account already has
	// one with the same [Message.ProviderID], which keeps its ID. Their
	// mailboxes replace the ones saved before. When one ProviderID appears
	// more than once, the last wins. Their ID and AccountID are ignored.
	// Each records the [SyncState.Generation] of [Change.State].
	Saved []Message
	// Deleted are the ProviderIDs of messages to delete; one the account
	// does not have, or one also in [Change.Saved], is skipped, so a
	// repeated change keeps a saved message's ID.
	Deleted []string
	// Updated replace the mailboxes and flags of messages the account has,
	// after [Change.Saved]; one it does not have is skipped, and so is one
	// whose stored [Message.Version] is newer than the update's. When one
	// ProviderID appears more than once, the last wins.
	Updated []MessageUpdate
	// DeleteEarlier is how many, at most, of the account's messages that no
	// step of the generation of [Change.State] saved to delete, after
	// [Change.Saved]: the provider no longer has them. 0 deletes none.
	DeleteEarlier int
}

// MessageUpdate is where one message stands after a page: its mailboxes
// and flags whole, not what changed, so applying it twice changes nothing
// more, and it replaces whatever the copy held, unless the copy's state is
// of a newer [MessageUpdate.Version].
type MessageUpdate struct {
	// ProviderID is the message's [Message.ProviderID].
	ProviderID string
	// MailboxProviderIDs are the [Mailbox.ProviderID]s of all the mailboxes
	// it is in, perhaps none, as [Message.MailboxProviderIDs].
	MailboxProviderIDs []string
	// Seen is [Message.Seen].
	Seen bool
	// Flagged is [Message.Flagged].
	Flagged bool
	// Version is the provider's change number this state was read at, as
	// [Message.Version]. The update is skipped for a message whose stored
	// version is newer, so a late write never undoes a newer one.
	Version uint64
}

// Written is what [Storage.UpdateSyncedMail] wrote.
type Written struct {
	// State is the saved sync state.
	State SyncState
	// EarlierDeleted counts the messages [Change.DeleteEarlier] deleted.
	EarlierDeleted int
}

// Service keeps connected accounts' copies in step with their provider:
// it answers a member's request to sync now and reports where each
// account's sync stands, picks the accounts the minute's schedule syncs,
// and runs the steps of full syncs and polls, which the jobs package runs
// in order. It also writes what a member changed at the provider, for
// conversation actions and label changes.
type Service struct {
	storage   Storage
	accounts  *connectedaccount.Service
	runs      scheduleRuns
	connector Connector
	now       func() time.Time
	logger    *slog.Logger
	// passes lets calls of [Service.Due] that overlap share one pass.
	passes singleflight.Group
}

// New returns sync's service given its storage, connected accounts for
// access tokens, the job client it asks about the schedule's runs, the
// mail provider's connector, a clock, and a logger.
func New(storage Storage, accounts *connectedaccount.Service, runs scheduleRuns, connector Connector, now func() time.Time, logger *slog.Logger) *Service {
	return &Service{storage: storage, accounts: accounts, runs: runs, connector: connector, now: now, logger: logger}
}
