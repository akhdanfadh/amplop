package conversation

import (
	"context"
	"errors"
	"slices"
	"uuid"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider"
	"amplop/internal/util/memberid"
)

// Action is a change a member makes to conversations, by its name in the
// API, as their provider's own rules apply it, e.g. what Trash does to a
// thread's other labels. A [Change] undoes it.
type Action string

// The actions, each beside its opposite.
const (
	ActionRead      Action = "read"
	ActionUnread    Action = "unread"
	ActionArchive   Action = "archive"   // out of the inbox
	ActionUnarchive Action = "unarchive" // back into the inbox
	ActionTrash     Action = "trash"
	ActionUntrash   Action = "untrash"
	ActionStar      Action = "star"
	ActionUnstar    Action = "unstar"
	ActionSpam      Action = "spam"   // reported as spam, out of the inbox
	ActionUnspam    Action = "unspam" // not spam, back into the inbox
)

// Actions lists every action, each beside its opposite.
var Actions = []Action{
	ActionRead, ActionUnread, ActionArchive, ActionUnarchive,
	ActionTrash, ActionUntrash, ActionStar, ActionUnstar,
	ActionSpam, ActionUnspam,
}

// OnNewest reports whether a changes only a conversation's newest message,
// [Summary.NewestMessageID], rather than every message of its thread.
//
// DESIGN: Star and Mark unread mark one message, as Gmail's own web app
// does: mail clients, Gmail's among them, open a conversation's unread
// messages, so marking each unread would open them all on the next visit,
// and a star on each shows on each. Their opposites clear every message,
// so Unstar and Mark read leave no star or unread message behind, and
// undoing them marks only the newest.
func (a Action) OnNewest() bool {
	return a == ActionStar || a == ActionUnread
}

// MaxActionIDs is how many conversations one action or change reaches at
// most, amplop's choice: half of what the provider budget
// ([provider.WithBudget]) fits at the slowest rate measured, so Gmail at
// twice as slow still fits. Against a Gmail account at actionConcurrency
// (2026-11-16), Gmail changed about 9 threads a second, 7 at its slowest
// (50 in 6.9 s); 100 in one action left 42 unchanged at the budget. Each
// costs a provider call, e.g. a Gmail call of 5, 10, or 20 of the member's
// 6,000 quota units a minute (Gmail's usage limits). A client acts on more
// in requests of this many.
const MaxActionIDs = 25

// Errors of [Service.Apply] a caller shows the member.
var (
	// ErrInvalidAction means an action is none of [Actions].
	ErrInvalidAction = errors.New("unknown conversation action")
	// ErrInvalidIDs means an action names no conversation, or more than
	// [MaxActionIDs].
	ErrInvalidIDs = errors.New("conversation count out of range")
)

// Apply applies action to userID's conversations of ids at their
// providers, and writes each thread's messages as the provider answers,
// one write per account, the accounts at once. It returns
// [provider.ErrNotConfigured] when Gmail is not offered,
// [ErrInvalidAction] and [ErrInvalidIDs] for bad input, and any other error
// as a failure of the whole action; a conversation's own failure is a
// [Refusal].
//
// DESIGN: amplop writes only what the provider answered, so it never shows
// a change the provider does not have, and copies none of the provider's
// rules, e.g. what Trash does to a thread's other labels.
func (s *Service) Apply(ctx context.Context, userID memberid.ID, action Action, ids []uuid.UUID) (Applied, error) {
	// Asked first, so without a Google client every request is refused
	// alike, whatever it names.
	if !s.accounts.Offers(provider.Gmail) {
		return Applied{}, provider.ErrNotConfigured
	}

	// 1. Refuse bad input before any read or provider call.
	if !slices.Contains(Actions, action) {
		return Applied{}, ErrInvalidAction
	}
	ids = uniqueIDs(ids)
	if len(ids) == 0 || len(ids) > MaxActionIDs {
		return Applied{}, ErrInvalidIDs
	}

	// 2. Find the member's threads; any other ID is not found.
	threads, err := s.storage.ListThreads(ctx, userID, ids)
	if err != nil {
		return Applied{}, err
	}
	reach := func(uuid.UUID) Reach { return action.Reach() }
	return s.run(ctx, userID, ids, threads, reach, func(ctx context.Context, token connectedaccount.AccessToken, thread Thread) ([]mailsync.MessageUpdate, error) {
		return s.connector.ChangeThread(ctx, token, thread, action)
	})
}
