package conversation

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"uuid"

	"golang.org/x/sync/errgroup"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider"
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
	// ReasonFailed means the provider failed, refused, or took too long, or
	// amplop ran out of time in a step of its own; trying again may work.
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
// token, calling it with ctx, as [Connector.ChangeThread] returns.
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
	// every account has ended. For the same reason a client that leaves
	// from here on stops nothing.
	ctx, stop := provider.Detached(ctx)
	defer stop()
	outcomes := make([]accountOutcome, 0, len(byAccount))
	for accountID, accountThreads := range byAccount {
		outcomes = append(outcomes, accountOutcome{accountID: accountID, threads: accountThreads})
	}
	group := errgroup.Group{}
	budget, cancel := provider.WithBudget(ctx)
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

// threadOutcome is one thread's part of an account's: what its provider
// call came to.
type threadOutcome struct {
	id uuid.UUID
	// updates are what amplop writes of the thread, none when it is
	// refused.
	updates []mailsync.MessageUpdate
	// reason is why the thread is refused, empty when it is not.
	reason Reason
	// err is the error of a thread refused as failed. A partly made change
	// has none here: it is written, so its thread is not refused.
	err error
}

// applyAccount applies call to outcome's threads at their provider,
// calling it within budget, writes what it answered with ctx, and records
// each thread's result in outcome. It returns an error only for a failure
// of the whole action, e.g. storage's or the request's time running out.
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
	if reason, ok := tokenReason(err); ok {
		s.logger.Log(ctx, stopLevel(err), "conversation action stopped", "account_id", outcome.accountID, "err", err)
		refuseAll(reason)
		return nil
	}
	if err != nil {
		return err
	}

	// 2. Read the account's version before any change, which the changes'
	// unversioned updates are written at.
	version, err := s.connector.Version(budget, token)
	if err != nil {
		reason, err := s.failedReason(budget, outcome.accountID, err)
		if err != nil {
			return err
		}
		refuseAll(reason)
		return nil
	}

	// 3. Change each thread at the provider.
	threads := make([]threadOutcome, len(outcome.threads))
	group := errgroup.Group{}
	group.SetLimit(actionConcurrency)
	for i, thread := range outcome.threads {
		group.Go(func() error {
			changed, err := call(budget, token, thread)
			result := resultOf(changed, err)
			switch result {
			case resultPartly:
				s.logger.WarnContext(ctx, "conversation change partly applied at provider",
					"account_id", outcome.accountID, "conversation_id", thread.ID, "err", err)
			case resultFailed:
				threads[i].err = err
				// A refused token is logged below: one line for the account
				// says so, or that the account stopped.
				if !refusedToken(err) {
					s.logger.WarnContext(ctx, "conversation action failed at provider",
						"account_id", outcome.accountID, "conversation_id", thread.ID, "err", err)
				}
			}
			threads[i].id = thread.ID
			threads[i].updates, threads[i].reason = result.written(changed)
			return nil
		})
	}
	// No call returns an error: threads holds each one's.
	_ = group.Wait()

	// first is a thread that failed on a refused token, if any. Whichever way
	// the action ends from here, one line for the account names the refusal,
	// or the account's state when that is why provider work for it stopped.
	first := slices.IndexFunc(threads, func(t threadOutcome) bool { return refusedToken(t.err) })

	// 4. Write every changed thread's messages at once, with ctx: the
	// provider has them now, whether or not the budget has run out.
	if err := s.writeChanged(ctx, token, version, threads, outcome); err != nil {
		if first >= 0 {
			s.logProviderFailure(ctx, outcome.accountID, threads[first].err)
		}
		return err
	}

	// 5. Refuse each thread that failed on a refused token for the
	// account's state, asked once for them all. Last, since asking can fail
	// the action, and what the provider changed must be written by then.
	// Not asked once the budget is over, which then ran out in another
	// thread's call or in the write above: no time is left to ask in, the
	// reason stays failed, and the log says that it was not asked. It does
	// not say which of the two was slow: that takes a look at the budget
	// before the write too, for a rare state that loses nothing saved.
	if first < 0 {
		return nil
	}
	if budget.Err() != nil {
		s.logProviderFailure(ctx, outcome.accountID, threads[first].err)
		s.logger.WarnContext(ctx, "conversation account state not asked", "account_id", outcome.accountID, "err", context.Cause(budget))
		return nil
	}
	reason, err := s.failedReason(budget, outcome.accountID, threads[first].err)
	if err != nil {
		return err
	}
	for _, thread := range threads {
		if refusedToken(thread.err) {
			outcome.refused[thread.id] = reason
		}
	}
	return nil
}

// writeChanged records each of threads in outcome as refused for its
// reason, or as changed when it has none, and writes the changed ones'
// updates with token, in one write, an update without a version at
// version. A write that cannot be made refuses the changed threads
// instead; the error returned is only one that fails the whole action,
// e.g. storage's.
func (s *Service) writeChanged(ctx context.Context, token connectedaccount.AccessToken, version uint64, threads []threadOutcome, outcome *accountOutcome) error {
	var written []mailsync.MessageUpdate
	for _, thread := range threads {
		if thread.reason != "" {
			outcome.refused[thread.id] = thread.reason
			continue
		}
		outcome.changed = append(outcome.changed, thread.id)
		written = append(written, versioned(thread.updates, version)...)
	}
	if len(outcome.changed) == 0 {
		return nil
	}
	err := s.syncs.UpdateMessages(ctx, token, outcome.accountID, written)
	switch {
	case errors.Is(err, mailsync.ErrNotFound):
		// The account was removed meanwhile, with its conversations.
		refuseChanged(outcome, ReasonNotFound)
		return nil
	case errors.Is(err, mailsync.ErrUnknownMailbox):
		// A message is in a label made since the last sync, and listing
		// the labels failed, a refused token included: nothing was
		// written, so amplop shows the threads as before, and the member
		// may try again. After a refused token, that next action names the
		// account's state if the account lost its access.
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
		errors.Is(err, provider.ErrOwnStepOutOfTime):
		return ReasonFailed, true
	default:
		return "", false
	}
}

// stopLevel returns the level to log err at, a token failure [tokenReason]
// has a reason for: info when whoever runs amplop has nothing to do, as a
// sync that ends for the same is logged, and a warning otherwise.
func stopLevel(err error) slog.Level {
	if connectedaccount.AccountStopped(err) {
		return slog.LevelInfo
	}
	return slog.LevelWarn
}

// refusedToken reports whether err says the provider refused the access
// token.
func refusedToken(err error) bool {
	return errors.Is(err, provider.ErrAccessTokenRefused)
}

// failedReason returns why threads of account accountID are refused after
// a provider call for them failed with err: [ReasonFailed], or, when the
// provider refused the token and hands out no other, the account's state
// as [tokenReason] names it. It logs err, unless the account's state
// explains it ([connectedaccount.AccountStopped]), and the error that gave
// the state. It returns an error when asking for that state failed in a way
// that fails the whole action, e.g. storage's.
func (s *Service) failedReason(ctx context.Context, accountID int64, err error) (Reason, error) {
	if !refusedToken(err) {
		s.logProviderFailure(ctx, accountID, err)
		return ReasonFailed, nil
	}
	after := s.accounts.AfterRefusal(ctx, accountID, err)
	if !connectedaccount.AccountStopped(after) {
		s.logProviderFailure(ctx, accountID, err)
	}
	if reason, ok := tokenReason(after); ok {
		s.logger.Log(ctx, stopLevel(after), "conversation action stopped", "account_id", accountID, "err", after)
		return reason, nil
	}
	// The provider handed out a new token: the account is as it was.
	if refusedToken(after) {
		return ReasonFailed, nil
	}
	return "", after
}

// logProviderFailure logs err, a provider call for account accountID that
// failed, as a warning.
func (s *Service) logProviderFailure(ctx context.Context, accountID int64, err error) {
	s.logger.WarnContext(ctx, "conversation action failed at provider", "account_id", accountID, "err", err)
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
