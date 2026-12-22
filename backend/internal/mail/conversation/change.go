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

// Mark is what a [Change] does to a conversation's star or unread mark.
type Mark string

const (
	// MarkKept leaves the mark as it is.
	MarkKept Mark = ""
	// MarkSet sets it on the conversation's newest message, as
	// [Action.OnNewest] does.
	MarkSet Mark = "set"
	// MarkCleared clears it from every message.
	MarkCleared Mark = "cleared"
)

// Change is a change of conversations as it is, by none of their
// provider's own rules: the places it adds them to and takes them out of,
// each the inbox, Spam, Trash, or one of the member's labels, and what it
// does to their star and unread marks. An action's [Applied.Undo] is one.
type Change struct {
	IDs     []uuid.UUID
	Add     []Place
	Remove  []Place
	Starred Mark
	Unread  Mark
}

// Reach is what an action or a [Change] may change of a conversation:
// its places, its star, its unread mark, or several of them. Its undo puts
// back only that, so a change made meanwhile by another client, or by a
// sync, is not taken back with it.
type Reach uint8

const (
	// ReachPlaces is the conversation's places: the inbox, Spam, Trash,
	// and its labels.
	ReachPlaces Reach = 1 << iota
	// ReachStar is its star.
	ReachStar
	// ReachUnread is its unread mark.
	ReachUnread
)

// Reach returns what a may change of a conversation: an action that moves
// it, its places; one that marks it, that mark.
func (a Action) Reach() Reach {
	switch a {
	case ActionArchive, ActionUnarchive, ActionTrash, ActionUntrash, ActionSpam, ActionUnspam:
		return ReachPlaces
	case ActionStar, ActionUnstar:
		return ReachStar
	case ActionRead, ActionUnread:
		return ReachUnread
	}
	return 0
}

// reach returns what c may change: its places when it names any, and each
// mark it sets or clears.
func (c Change) reach() Reach {
	var reach Reach
	if len(c.Add) > 0 || len(c.Remove) > 0 {
		reach |= ReachPlaces
	}
	if c.Starred != MarkKept {
		reach |= ReachStar
	}
	if c.Unread != MarkKept {
		reach |= ReachUnread
	}
	return reach
}

// MaxChangePlaces is how many places one [Change] adds at most, and how
// many it removes, amplop's choice: Gmail takes at most 100 labels to add
// and 100 to remove per threads.modify (users.threads.modify reference).
// The same limit on both, so an undo, which swaps them, is a change taken
// too; the Google client sends cleared marks in a call of their own when
// the labels leave no room for them.
const MaxChangePlaces = 100

// ChangeViews are the views a [Change] can add to or take out of, in a
// fixed order; the others follow from them and the marks.
var ChangeViews = []View{ViewInbox, ViewSpam, ViewTrash}

// Errors of [Service.ApplyChanges] a caller shows the member.
var (
	// ErrEmptyChange means a change changes nothing.
	ErrEmptyChange = errors.New("conversation change changes nothing")
	// ErrPlaceTwice means a change adds and removes one place, or names it
	// twice.
	ErrPlaceTwice = errors.New("conversation change names a place twice")
	// ErrUnchangeablePlace means a change names a view that follows from
	// others, e.g. Sent.
	ErrUnchangeablePlace = errors.New("conversation change names a view it cannot change")
)

// PlaceMailbox is a place a [Change] can add a conversation to or take it
// out of in one account, with its mailbox's ID at the provider.
type PlaceMailbox struct {
	AccountID  int64
	Place      Place
	ProviderID string
}

// Modification is a [Change] to one thread as its provider names it: the
// mailboxes, by provider ID, it adds the thread's messages to and takes
// them out of, and its marks.
type Modification struct {
	AddMailboxes    []string
	RemoveMailboxes []string
	Starred         Mark
	Unread          Mark
}

// ValidateChange holds change to what [Service.ApplyChanges] takes,
// its IDs aside: it changes something, names each place once, and only
// the inbox, Spam, Trash, or labels. It returns [ErrEmptyChange],
// [ErrPlaceTwice], or [ErrUnchangeablePlace].
func ValidateChange(change Change) error {
	if len(change.Add) == 0 && len(change.Remove) == 0 && change.Starred == MarkKept && change.Unread == MarkKept {
		return ErrEmptyChange
	}
	places := slices.Concat(change.Add, change.Remove)
	for i, place := range places {
		if place.View != "" && !slices.Contains(ChangeViews, place.View) {
			return ErrUnchangeablePlace
		}
		if slices.Contains(places[:i], place) {
			return ErrPlaceTwice
		}
	}
	return nil
}

// ApplyChanges applies changes to userID's conversations at their
// providers, as [Service.Apply] applies an action, each conversation
// its own change. It returns [provider.ErrNotConfigured] when
// Gmail is not offered; [ErrInvalidIDs] when the changes name no
// conversation, more than [MaxActionIDs], or one twice; the errors of
// [ValidateChange]; and [ErrLabelNotFound] when a place is not in a
// conversation's account, e.g. a label of another account or one deleted
// since.
func (s *Service) ApplyChanges(ctx context.Context, userID memberid.ID, changes []Change) (Applied, error) {
	// Asked first, as [Service.Apply] asks.
	if !s.accounts.Offers(provider.Gmail) {
		return Applied{}, provider.ErrNotConfigured
	}

	// 1. Refuse bad input before any read or provider call.
	var ids []uuid.UUID
	byID := make(map[uuid.UUID]Change)
	for _, change := range changes {
		if err := ValidateChange(change); err != nil {
			return Applied{}, err
		}
		for _, id := range change.IDs {
			if _, twice := byID[id]; twice {
				return Applied{}, ErrInvalidIDs
			}
			byID[id] = change
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 || len(ids) > MaxActionIDs {
		return Applied{}, ErrInvalidIDs
	}

	// 2. Find the member's threads, and name each one's change as its
	// provider does, before any provider call.
	threads, err := s.storage.ListThreads(ctx, userID, ids)
	if err != nil {
		return Applied{}, err
	}
	mailboxes, err := s.storage.ListPlaceMailboxes(ctx, userID)
	if err != nil {
		return Applied{}, err
	}
	modifications := make(map[uuid.UUID]Modification, len(threads))
	for _, thread := range threads {
		modification, err := modificationOf(byID[thread.ID], thread.AccountID, mailboxes)
		if err != nil {
			return Applied{}, err
		}
		modifications[thread.ID] = modification
	}

	reach := func(id uuid.UUID) Reach { return byID[id].reach() }
	return s.run(ctx, userID, ids, threads, reach, func(ctx context.Context, token connectedaccount.AccessToken, thread Thread) ([]mailsync.MessageUpdate, error) {
		return s.connector.ModifyThread(ctx, token, thread, modifications[thread.ID])
	})
}

// modificationOf returns change as accountID's provider names it, from
// mailboxes, or [ErrLabelNotFound] for a place accountID does not have.
func modificationOf(change Change, accountID int64, mailboxes []PlaceMailbox) (Modification, error) {
	providerIDs := func(places []Place) ([]string, error) {
		ids := make([]string, 0, len(places))
		for _, place := range places {
			i := slices.IndexFunc(mailboxes, func(m PlaceMailbox) bool {
				return m.AccountID == accountID && m.Place == place
			})
			if i < 0 {
				return nil, ErrLabelNotFound
			}
			ids = append(ids, mailboxes[i].ProviderID)
		}
		return ids, nil
	}
	add, err := providerIDs(change.Add)
	if err != nil {
		return Modification{}, err
	}
	remove, err := providerIDs(change.Remove)
	if err != nil {
		return Modification{}, err
	}
	return Modification{AddMailboxes: add, RemoveMailboxes: remove, Starred: change.Starred, Unread: change.Unread}, nil
}
