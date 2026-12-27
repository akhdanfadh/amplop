package conversation

import (
	"context"
	"time"
	"uuid"

	"amplop/internal/util/memberid"
)

// Storage reads conversations, each derived from synchronized mail, and
// the threads and places an action or a change reaches. It only reads:
// the provider's answers are written through [mailsync.Service].
type Storage interface {
	// ListConversations returns up to query.Limit of userID's
	// conversations in query.Place, newest first, then by ID descending,
	// each older than query.Before. It returns [ErrAccountNotFound] when
	// userID has no account query.Account, and [ErrLabelNotFound] when
	// userID has no label query.Place.Mailbox. A label of an account other
	// than query.Account lists nothing.
	ListConversations(ctx context.Context, userID memberid.ID, query Query) ([]Conversation, error)

	// CountConversationsAfter returns how many of userID's conversations in
	// place, of account or [EveryAccount], are dated after after, with the
	// errors of [Storage.ListConversations].
	CountConversationsAfter(ctx context.Context, userID memberid.ID, place Place, account int64, after time.Time) (int, error)

	// ListPlaceCounts returns how many conversations of each place of
	// userID's accounts are unread, in a stable order: the accounts in the
	// order they were connected, each with every view in [Views] order, then
	// its own labels by name in code point order, each with the label it
	// nests under.
	ListPlaceCounts(ctx context.Context, userID memberid.ID) ([]PlaceCount, error)

	// ReadConversation returns userID's conversation id with its source
	// and every message of its thread, drafts too, oldest first, each with
	// its mailboxes by name in code point order, or [ErrNotFound];
	// [Detail.ProviderURL] is left empty. It checks the conversation is
	// userID's first, then reads its messages from the same snapshot, so
	// they are the thread's as that check saw it.
	ReadConversation(ctx context.Context, userID memberid.ID, id uuid.UUID) (Detail, error)

	// ListThreads returns userID's conversations of ids with their
	// threads and newest messages, leaving out any that is not theirs.
	ListThreads(ctx context.Context, userID memberid.ID, ids []uuid.UUID) ([]Thread, error)

	// ReadConversations returns userID's conversations of ids, in the
	// order of ids, leaving out any that is not theirs.
	ReadConversations(ctx context.Context, userID memberid.ID, ids []uuid.UUID) ([]Conversation, error)

	// ListPlaceMailboxes returns the places of userID's accounts a
	// [Change] can add a conversation to or take it out of, each with its
	// mailbox at the provider: each account's inbox, Spam, and Trash, and
	// the member's own labels.
	ListPlaceMailboxes(ctx context.Context, userID memberid.ID) ([]PlaceMailbox, error)
}
