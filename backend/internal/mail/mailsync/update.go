package mailsync

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"amplop/internal/mail/connectedaccount"
)

// UpdateMessages writes updates, where accountID's messages stand at the
// provider after a member's change there, with their conversations,
// keeping the sync state. A mailbox the account does not have yet is
// listed with token, which must be one [connectedaccount.Service.Token]
// returned for accountID, and saved first; one still unknown is left out.
// It returns [ErrNotFound] when the account has no sync state, and an
// error wrapping [ErrUnknownMailbox] when that list failed; on any error
// it writes nothing.
func (s *Service) UpdateMessages(ctx context.Context, token connectedaccount.AccessToken, accountID int64, updates []MessageUpdate) error {
	held := func() (connectedaccount.AccessToken, error) { return token, nil }
	return s.writeListed(ctx, held, Change{Updated: updates}, func(change Change) error {
		_, err := s.storage.UpdateSyncedMail(ctx, accountID, func(current SyncState) (Change, error) {
			// Read once the state is locked (package README, "One lock").
			change.State = current
			return change, nil
		})
		return err
	})
}

// RefreshMailboxes lists accountID's mailboxes at the provider with token,
// which must be one [connectedaccount.Service.Token] returned for
// accountID, and saves them as a sync does, keeping the sync state. It
// returns [ErrNotFound] when the account has no sync state.
func (s *Service) RefreshMailboxes(ctx context.Context, token connectedaccount.AccessToken, accountID int64) error {
	mailboxes, err := s.mailboxes(ctx, token)
	if err != nil {
		return err
	}
	_, err = s.storage.UpdateSyncedMail(ctx, accountID, func(current SyncState) (Change, error) {
		return Change{State: current, Mailboxes: mailboxes}, nil
	})
	return err
}

// writeListed writes change with write. When write returns
// [ErrUnknownMailbox], it lists the mailboxes with the token that token
// returns, leaves out of change what is still unknown, and writes again
// with the list. A failed list returns an error wrapping
// [ErrUnknownMailbox] and the list's error.
func (s *Service) writeListed(ctx context.Context, token func() (connectedaccount.AccessToken, error), change Change, write func(Change) error) error {
	err := write(change)
	if !errors.Is(err, ErrUnknownMailbox) {
		return err
	}

	// A message names a mailbox made since they were listed, or one
	// deleted since the change was read: listing them again mends the
	// first, and leaving out what is still unknown the second.
	held, err := token()
	if err != nil {
		return err
	}
	mailboxes, err := s.mailboxes(ctx, held)
	if err != nil {
		return fmt.Errorf("%w: %w", ErrUnknownMailbox, err)
	}
	change.Mailboxes = mailboxes
	change.Saved, change.Updated = withKnownMailboxes(mailboxes, change.Saved, change.Updated)
	return write(change)
}

// MarkBodyFailed records at as when fetching the content of accountID's
// message messageID last failed for good, which message content's
// background fetch reads. It changes nothing when the account no longer
// has the message.
func (s *Service) MarkBodyFailed(ctx context.Context, accountID int64, messageID uuid.UUID, at time.Time) error {
	return s.storage.MarkBodyFailed(ctx, accountID, messageID, at)
}
