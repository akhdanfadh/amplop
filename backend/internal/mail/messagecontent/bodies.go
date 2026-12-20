package messagecontent

import (
	"context"
	"errors"
	"fmt"
	"time"

	"amplop/internal/mail/mailsync"
)

const (
	// bodyBatch is how many messages one [Service.FetchDue] fetches, amplop's
	// choice: at Gmail's 80 a minute, a step of about 15 seconds.
	bodyBatch = 20
	// retryFailedAfter is how long the background fetch skips a message
	// whose fetch failed for good, amplop's choice: such a failure seldom
	// passes, so the minute's fetch does not ask again each time, while a
	// provider that changes its mind is asked again the next day.
	retryFailedAfter = 24 * time.Hour
)

// Batch is what one [Service.FetchDue] did.
type Batch struct {
	Saved  int  // messages whose content it saved
	Failed int  // messages whose fetch failed for good
	More   bool // whether more messages may be due
}

// DueAccounts returns the accounts whose messages' bodies the background
// fetch takes: those whose member is active, which need no reconnect,
// whose full sync is complete, and which have a message without parts
// received within [mailsync.Window], in no junk or trash mailbox, whose
// fetch has not failed within the last day.
//
// DESIGN: Bodies wait for the full sync, which copies metadata at the
// whole of the account's provider pace: a member waits for the list, while
// a body is fetched when they open its message anyway. The accounts are
// found from their data each time, not from events, so a run that ended
// at its limit or failed, or a failure's day that passed, is picked up the
// next time without anything having to remember it.
func (s *Service) DueAccounts(ctx context.Context) ([]int64, error) {
	accounts, err := s.storage.AccountsWithDueBodies(ctx, dueFilterAt(s.now()))
	if err != nil {
		return nil, fmt.Errorf("list accounts with due bodies: %w", err)
	}
	return accounts, nil
}

// FetchDue fetches and saves the content of the newest of account
// accountID's messages whose bodies are due, as [Service.DueAccounts]
// counts them, one at a time. A message whose fetch fails for good is
// recorded and skipped for a day. It returns what it did, the access error
// that stops the account's provider work, or the first other error, which
// ends the batch: the next one fetches the rest.
func (s *Service) FetchDue(ctx context.Context, accountID int64) (Batch, error) {
	// 1. Take an access token, which stops a stopped account before any
	// provider call.
	token, err := s.accounts.Token(ctx, accountID)
	if err != nil {
		return Batch{}, err
	}

	// 2. Take the newest messages due. Asked again each batch, so mail that
	// arrives during a long fetch goes first.
	pending, err := s.storage.MessagesNeedingBodies(ctx, accountID, dueFilterAt(s.now()), bodyBatch)
	if err != nil {
		return Batch{}, fmt.Errorf("list messages needing bodies: %w", err)
	}

	// 3. Fetch each in turn: one fetch at a time keeps the account's pace
	// free for a sync's fetches meanwhile.
	batch := Batch{More: len(pending) == bodyBatch}
	for _, message := range pending {
		err := s.fetch(ctx, token, message)
		switch {
		case err == nil:
			batch.Saved++
		// Synchronization deleted it meanwhile.
		case errors.Is(err, ErrMessageNotFound):
		case failsForGood(err):
			s.logger.WarnContext(ctx, "message body fetch failed", "account_id", accountID, "message_id", message.ID, "err", err)
			if err := s.syncs.MarkBodyFailed(ctx, accountID, message.ID, s.now().UTC()); err != nil {
				return batch, fmt.Errorf("mark body failed: %w", err)
			}
			batch.Failed++
		default:
			return batch, err
		}
	}
	return batch, nil
}

// dueFilterAt returns the background fetch's policy as of now: the mail
// synchronization keeps, failures skipped for a day, and no spam or trash.
func dueFilterAt(now time.Time) DueFilter {
	now = now.UTC()
	return DueFilter{
		Since:         now.Add(-mailsync.Window),
		FailedSince:   now.Add(-retryFailedAfter),
		ExcludedRoles: mailsync.MetadataOnlyRoles(),
	}
}

// failsForGood reports whether err, from fetching one message, fails it
// whenever it is fetched soon again.
func failsForGood(err error) bool {
	return errors.Is(err, ErrGone) || errors.Is(err, ErrTooLarge) || errors.Is(err, ErrUnreadable) ||
		errors.Is(err, ErrTooManyParts)
}
