package conversation

import (
	"context"
	"errors"
	"slices"
	"uuid"

	"golang.org/x/sync/errgroup"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/util/providerbudget"
	"amplop/internal/util/memberid"
)

// Reason is why an action left a conversation as it was.
type Reason string

const (
	// ReasonNotFound means the member has no such conversation, or the
	// provider no longer has its thread; the next sync removes it.
	ReasonNotFound Reason = "not-found"
	// ReasonNeedsReconnect means the conversation's account must be
	// reconnected before amplop can reach its provider.
	ReasonNeedsReconnect Reason = "needs-reconnect"
	// ReasonFailed means the provider failed, refused, or took too long;
	// trying again may work.
	ReasonFailed Reason = "failed"
)

// Refusal is a conversation an action left as it was, and why.
type Refusal struct {
	ID     uuid.UUID
	Reason Reason
}

// Applied is what an action or a change did.
type Applied struct {
	// Conversations are the ones it changed, as they stand after, in the
	// order asked; one that no longer exists is left out.
	Conversations []Conversation
	// Refused are the ones it left as they were, in the order asked.
	Refused []Refusal
	// Undo are the changes that put each changed conversation back as it
	// was, conversations needing the same change together, in the order
	// asked (undoOf); one it left as it was is in none.
	Undo []Change
}

// Thread is one of a member's conversations as an action reaches its
// provider.
type Thread struct {
	ID               uuid.UUID
	AccountID        int64
	ProviderThreadID string
	// ProviderNewestMessageID is the provider's ID of the conversation's
	// [Summary.NewestMessageID], which an action that is [Action.OnNewest]
	// changes.
	ProviderNewestMessageID string
}

// threadCall applies one action or change to thread at its provider with
// token, calling it with ctx, as [Provider.ChangeThread] returns.
type threadCall func(ctx context.Context, token connectedaccount.AccessToken, thread Thread) ([]mailsync.MessageUpdate, error)

// actionConcurrency bounds one account's provider calls in flight, amplop's
// choice, as package google bounds its fetches: providers limit a user's
// concurrent requests, Gmail at a number it does not publish.
const actionConcurrency = 4

// run applies call to threads, userID's conversations of ids, at their
// providers, and writes each thread's messages as the provider answers,
// one write per account, the accounts at once. It returns what changed,
// refusing every ID with no thread as not found, and the changes that
// undo it, each within what reach says call may change of that
// conversation.
//
// DESIGN: the undo is the difference between each conversation's row
// before and after, within its reach, so it puts back only what this
// changed: a label added meanwhile elsewhere stays, and a star or unread
// mark that changed during a move, e.g. a new reply's, is not taken back.
func (s *Service) run(ctx context.Context, userID memberid.ID, ids []uuid.UUID, threads []Thread, reach func(uuid.UUID) Reach, call threadCall) (Applied, error) {
	reasons := make(map[uuid.UUID]Reason, len(ids))
	for _, id := range ids {
		reasons[id] = ReasonNotFound
	}
	byAccount := make(map[int64][]Thread)
	found := make([]uuid.UUID, 0, len(threads))
	for _, thread := range threads {
		delete(reasons, thread.ID)
		byAccount[thread.AccountID] = append(byAccount[thread.AccountID], thread)
		found = append(found, thread.ID)
	}

	// 1. Read the rows as they stand before any change, which the undo
	// returns to.
	before, err := s.storage.ReadConversations(ctx, userID, found)
	if err != nil {
		return Applied{}, err
	}

	// 2. Act at each account's provider, all at once, within the budget. An
	// account that fails cancels no other: another's provider may have made
	// a change that is still to be written. The action then fails once
	// every account has ended.
	outcomes := make([]accountOutcome, 0, len(byAccount))
	for accountID, accountThreads := range byAccount {
		outcomes = append(outcomes, accountOutcome{accountID: accountID, threads: accountThreads})
	}
	group := errgroup.Group{}
	budget, cancel := providerbudget.Within(ctx)
	defer cancel()
	for i := range outcomes {
		group.Go(func() error {
			return s.applyAccount(ctx, budget, call, &outcomes[i])
		})
	}
	if err := group.Wait(); err != nil {
		return Applied{}, err
	}

	// 3. Read the changed rows as they stand after every account's write.
	isChanged := make(map[uuid.UUID]bool)
	for _, outcome := range outcomes {
		for _, id := range outcome.changed {
			isChanged[id] = true
		}
		for id, reason := range outcome.refused {
			reasons[id] = reason
		}
	}
	changed := slices.DeleteFunc(slices.Clone(ids), func(id uuid.UUID) bool { return !isChanged[id] })
	rows, err := s.storage.ReadConversations(ctx, userID, changed)
	if err != nil {
		return Applied{}, err
	}
	applied := Applied{Conversations: rows, Refused: []Refusal{}, Undo: undoOf(before, rows, reach)}
	for _, id := range ids {
		if reason, ok := reasons[id]; ok {
			applied.Refused = append(applied.Refused, Refusal{ID: id, Reason: reason})
		}
	}
	return applied, nil
}

// accountOutcome is one account's part of an action: its threads, and
// which conversations changed and which were refused.
type accountOutcome struct {
	accountID int64
	threads   []Thread
	changed   []uuid.UUID
	refused   map[uuid.UUID]Reason
}

// applyAccount applies call to outcome's threads at their provider,
// calling it within budget, writes what it answered with ctx, and records
// each thread's result in outcome. It returns an error only for a failure
// of the whole action, e.g. storage's or ctx ending.
//
// DESIGN: an update the provider answers without a version, as Gmail's
// label changes and Trash do, is written at the account's version read
// before the calls. Every version amplop held then was read earlier, so the
// write passes as not late, unless a poll stores a newer one meanwhile and
// wins; a change made after that version carries a greater one, so the
// poll that brings it still writes over this one, and the action's own
// record comes again with that poll.
func (s *Service) applyAccount(ctx, budget context.Context, call threadCall, outcome *accountOutcome) error {
	outcome.refused = make(map[uuid.UUID]Reason)
	refuseAll := func(reason Reason) {
		for _, thread := range outcome.threads {
			outcome.refused[thread.ID] = reason
		}
	}

	// 1. Take a token; an account its provider cannot be reached for
	// refuses every thread.
	token, err := s.accounts.Token(budget, outcome.accountID)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if reason, ok := tokenReason(err); ok {
		s.logger.WarnContext(ctx, "conversation action stopped", "account_id", outcome.accountID, "err", err)
		refuseAll(reason)
		return nil
	}
	if err != nil {
		return err
	}

	// 2. Read the account's version before any change, which the changes'
	// unversioned updates are written at.
	version, err := s.provider.Version(budget, token)
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if err != nil {
		s.logger.WarnContext(ctx, "conversation action failed at provider", "account_id", outcome.accountID, "err", err)
		refuseAll(ReasonFailed)
		return nil
	}

	// 3. Change each thread at the provider.
	updates := make([][]mailsync.MessageUpdate, len(outcome.threads))
	reasons := make([]Reason, len(outcome.threads))
	group := errgroup.Group{}
	group.SetLimit(actionConcurrency)
	for i, thread := range outcome.threads {
		group.Go(func() error {
			changed, err := call(budget, token, thread)
			if ctx.Err() != nil {
				return ctx.Err()
			}
			result := resultOf(changed, err)
			switch result {
			case resultPartly:
				s.logger.WarnContext(ctx, "conversation change partly applied at provider",
					"account_id", outcome.accountID, "conversation_id", thread.ID, "err", err)
			case resultFailed:
				s.logger.WarnContext(ctx, "conversation action failed at provider",
					"account_id", outcome.accountID, "conversation_id", thread.ID, "err", err)
			}
			updates[i], reasons[i] = result.written(changed)
			return nil
		})
	}
	if err := group.Wait(); err != nil {
		return err
	}

	// 4. Write every changed thread's messages at once, with ctx: the
	// provider has them now, whether or not the budget has run out.
	var written []mailsync.MessageUpdate
	for i, thread := range outcome.threads {
		if reasons[i] != "" {
			outcome.refused[thread.ID] = reasons[i]
			continue
		}
		outcome.changed = append(outcome.changed, thread.ID)
		written = append(written, versioned(updates[i], version)...)
	}
	if len(outcome.changed) == 0 {
		return nil
	}
	err = s.syncs.UpdateMessages(ctx, token, outcome.accountID, written)
	switch {
	case errors.Is(err, mailsync.ErrNotFound):
		// The account was removed meanwhile, with its conversations.
		refuseChanged(outcome, ReasonNotFound)
		return nil
	case errors.Is(err, mailsync.ErrUnknownMailbox):
		// A message is in a label made since the last sync, and listing
		// the labels failed: nothing was written, so amplop shows the
		// threads as before, and the member may try again.
		s.logger.WarnContext(ctx, "conversation change not written", "account_id", outcome.accountID, "err", err)
		refuseChanged(outcome, ReasonFailed)
		return nil
	}
	return err
}

// refuseChanged refuses every thread outcome changed, for reason.
func refuseChanged(outcome *accountOutcome, reason Reason) {
	for _, id := range outcome.changed {
		outcome.refused[id] = reason
	}
	outcome.changed = nil
}

// threadResult is what one provider call did to its thread.
type threadResult uint8

const (
	// resultChanged means the provider made the change.
	resultChanged threadResult = iota
	// resultPartly means the provider kept part of the change before it
	// failed: written, so the row shows where the thread stands, and the
	// undo puts back only that part.
	resultPartly
	// resultNotFound means the provider no longer has the thread.
	resultNotFound
	// resultFailed means the provider failed, refused, or took too long.
	resultFailed
)

// resultOf returns what a provider call that answered changed and err did
// to its thread.
func resultOf(changed []mailsync.MessageUpdate, err error) threadResult {
	switch {
	case err != nil && len(changed) > 0:
		return resultPartly
	case errors.Is(err, ErrNotFound):
		return resultNotFound
	case err != nil:
		return resultFailed
	default:
		return resultChanged
	}
}

// written returns the updates of changed a thread with result r writes,
// and why it is refused, empty when it is not.
func (r threadResult) written(changed []mailsync.MessageUpdate) ([]mailsync.MessageUpdate, Reason) {
	switch r {
	case resultNotFound:
		return nil, ReasonNotFound
	case resultFailed:
		return nil, ReasonFailed
	default:
		return changed, ""
	}
}

// versioned returns updates with each version the provider left out, zero,
// set to version.
func versioned(updates []mailsync.MessageUpdate, version uint64) []mailsync.MessageUpdate {
	out := make([]mailsync.MessageUpdate, len(updates))
	for i, update := range updates {
		if update.Version == 0 {
			update.Version = version
		}
		out[i] = update
	}
	return out
}

// tokenReason returns why an account's threads are refused when taking its
// token failed with err, and false for an error that fails the action.
func tokenReason(err error) (Reason, bool) {
	switch {
	case err == nil:
		return "", false
	case errors.Is(err, connectedaccount.ErrNotFound), errors.Is(err, connectedaccount.ErrDeactivated):
		return ReasonNotFound, true
	case errors.Is(err, connectedaccount.ErrNeedsReconnect), errors.Is(err, connectedaccount.ErrTokenUnreadable):
		return ReasonNeedsReconnect, true
	case errors.Is(err, connectedaccount.ErrRefreshFailed), errors.Is(err, connectedaccount.ErrCredentialChanged),
		errors.Is(err, context.DeadlineExceeded):
		return ReasonFailed, true
	default:
		return "", false
	}
}

// uniqueIDs returns ids without repeats, in their first order.
func uniqueIDs(ids []uuid.UUID) []uuid.UUID {
	seen := make(map[uuid.UUID]bool, len(ids))
	unique := make([]uuid.UUID, 0, len(ids))
	for _, id := range ids {
		if !seen[id] {
			seen[id] = true
			unique = append(unique, id)
		}
	}
	return unique
}
