package mailsync

import (
	"context"
	"errors"
	"time"
)

const (
	// Window is how far back a full sync copies, by the provider's own
	// timestamp. Mail that ages out of it stays in the copy until the
	// provider deletes it: a later full sync reaches back to it.
	Window = 90 * 24 * time.Hour
	// deleteBatch is the most earlier messages one [Service.DeleteEarlier]
	// deletes, amplop's choice, so one transaction stays short however much
	// the provider deleted, and the content and search work each deletion
	// adds stays bounded.
	deleteBatch = 1000
)

// Run is one full sync of an account, as each of its steps shares it.
type Run struct {
	// Generation is the full sync's [SyncState.Generation]; 0 before
	// [Service.StartFullSync] gave it one.
	Generation int
	// Since is where the window starts: the full sync copies the messages
	// the provider received after it.
	Since time.Time
	// Position is the [SyncState.Position] [Service.StartFullSync] saved,
	// which the run's first poll during the copy reads changes since.
	Position string
}

// ListQuery asks for one page of an account's messages.
type ListQuery struct {
	// Since leaves out messages the provider received at or before it, by
	// the provider's own timestamp. A provider may compare at a coarser
	// time than it stamps, e.g. Gmail's whole seconds, so a page may hold
	// messages just before it.
	Since time.Time
	// IncludeJunkAndTrash lists the messages in the mailboxes with
	// [RoleJunk] and [RoleTrash] too; false leaves them out.
	IncludeJunkAndTrash bool
	// PageToken is the [MessagePage.NextPageToken] of the page before;
	// empty for the first page.
	PageToken string
}

// MessagePage is one page of a listing, newest first.
type MessagePage struct {
	// ProviderIDs are the listed messages' [Message.ProviderID]s.
	ProviderIDs []string
	// NextPageToken asks for the next page; empty on the last.
	NextPageToken string
}

// MetadataOnlyRoles returns the roles of the mailboxes whose messages
// amplop keeps as metadata only, never fetching their bodies in the
// background: spam and trash.
func MetadataOnlyRoles() []Role {
	return []Role{RoleJunk, RoleTrash}
}

// StartFullSync begins account accountID's full sync: it saves the
// account's mailboxes and current position, and a new generation,
// running. Its progress counts the messages saved with that generation. It
// returns the run its other steps share, whose window starts [Window]
// before now, or just before the oldest message the copy holds if that is
// earlier.
func (s *Service) StartFullSync(ctx context.Context, accountID int64) (Run, error) {
	// 1. Take an access token, which stops a stopped account before any
	// provider call.
	token, err := s.accounts.Token(ctx, accountID)
	if err != nil {
		return Run{}, err
	}

	// 2. List the mailboxes, which the pages' messages name.
	mailboxes, err := s.provider.Mailboxes(ctx, token)
	if err != nil {
		return Run{}, providerFailed("list mailboxes", err)
	}
	// nil would leave the saved mailboxes; none listed means none left.
	if mailboxes == nil {
		mailboxes = []Mailbox{}
	}

	// 3. Read the position before any page is listed, so the first poll
	// replays every change made while the full sync ran.
	position, err := s.provider.Position(ctx, token)
	if err != nil {
		return Run{}, providerFailed("read position", err)
	}

	// 4. Find the oldest stored message, which the window reaches back to.
	now := s.now().UTC()
	oldest, ok, err := s.storage.OldestMessage(ctx, accountID)
	if err != nil {
		return Run{}, err
	}
	var held *time.Time
	if ok {
		held = &oldest
	}
	since := windowStart(now, held)

	// 5. Save them with a new generation, running.
	written, err := s.storage.UpdateSyncedMail(ctx, accountID, func(current SyncState) (Change, error) {
		return Change{State: fullSyncStarted(current, position), Mailboxes: mailboxes}, nil
	})
	if err != nil {
		return Run{}, err
	}
	return Run{Generation: written.State.Generation, Since: since, Position: position}, nil
}

// CopyPage copies the listing page of run's window for account accountID
// that pageToken asks for, empty for the first. It saves the messages
// listed, with run's generation, and deletes the ones gone before their
// fetch. It returns the next page's token, empty after the last, and
// [ErrSuperseded] when run is no longer the account's full sync.
func (s *Service) CopyPage(ctx context.Context, accountID int64, run Run, pageToken string) (string, error) {
	// 1. Take an access token, which stops a stopped account before any
	// provider call.
	token, err := s.accounts.Token(ctx, accountID)
	if err != nil {
		return "", err
	}

	// 2. List the page and fetch its messages' metadata. Spam and Trash are
	// copied too, so moving a message in or out of them is a mailbox change.
	query := ListQuery{Since: run.Since, IncludeJunkAndTrash: true, PageToken: pageToken}
	listed, err := s.provider.ListMessages(ctx, token, query)
	if err != nil {
		return "", providerFailed("list messages", err)
	}
	fetched, err := s.provider.Messages(ctx, token, accountID, listed.ProviderIDs)
	if err != nil {
		return "", providerFailed("fetch messages", err)
	}

	// 3. Keep the messages inside the window.
	saved := inWindow(fetched.Messages, run.Since)

	// 4. Save them, while the run is still the account's. A deactivation or
	// a refused token that lands while the page's metadata is fetched does
	// not stop this save: the page was read while the account could sync,
	// and the next step stops.
	write := func(mailboxes []Mailbox, saved []Message) error {
		_, err := s.storage.UpdateSyncedMail(ctx, accountID, func(current SyncState) (Change, error) {
			if !isRunning(current, run) {
				return Change{}, ErrSuperseded
			}
			return Change{State: current, Mailboxes: mailboxes, Saved: saved, Deleted: fetched.Gone}, nil
		})
		return err
	}
	err = write(nil, saved)
	if errors.Is(err, ErrUnknownMailbox) {
		// A message names a mailbox made since StartFullSync listed them, or
		// one deleted since it was fetched: listing them again mends the
		// first, and leaving out what is still unknown the second.
		mailboxes, listErr := s.provider.Mailboxes(ctx, token)
		if listErr != nil {
			return "", providerFailed("list mailboxes", listErr)
		}
		if mailboxes == nil {
			mailboxes = []Mailbox{}
		}
		known, _ := withKnownMailboxes(mailboxes, saved, nil)
		err = write(mailboxes, known)
	}
	if err != nil {
		return "", err
	}
	return listed.NextPageToken, nil
}

// DeleteEarlier deletes up to deleteBatch of account accountID's messages
// that no step of run saved: the provider no longer has them. It reports
// whether more may be left, and returns [ErrSuperseded] when run is no
// longer the account's full sync, or a stop error of
// [connectedaccount.Service.Check] when its provider work stopped.
func (s *Service) DeleteEarlier(ctx context.Context, accountID int64, run Run) (bool, error) {
	// 1. Stop for a stopped account before deleting anything, so a member
	// deactivated after the last page keeps their copy as it was.
	if err := s.accounts.Check(ctx, accountID); err != nil {
		return false, err
	}

	// 2. Delete a batch, while the run is still the account's.
	written, err := s.storage.UpdateSyncedMail(ctx, accountID, func(current SyncState) (Change, error) {
		if !isRunning(current, run) {
			return Change{}, ErrSuperseded
		}
		return Change{State: current, DeleteEarlier: deleteBatch}, nil
	})
	if err != nil {
		return false, err
	}
	return moreEarlier(written.EarlierDeleted), nil
}

// FinishFullSync records account accountID's full sync run as complete,
// and the last sync as finished now, without a failure. It returns
// [ErrSuperseded] when run is no longer the account's full sync, or a stop
// error of [connectedaccount.Service.Check] when its provider work
// stopped.
func (s *Service) FinishFullSync(ctx context.Context, accountID int64, run Run) error {
	// 1. Stop for a stopped account before recording the sync complete, so
	// it ends waiting whichever step it reached.
	if err := s.accounts.Check(ctx, accountID); err != nil {
		return err
	}

	// 2. Record it complete, while the run is still the account's.
	_, err := s.storage.UpdateSyncedMail(ctx, accountID, func(current SyncState) (Change, error) {
		// Read once the state is locked (package README, "One lock").
		state, err := fullSyncFinished(current, run, s.now().UTC())
		return Change{State: state}, err
	})
	return err
}

// WaitFullSync records that account accountID's full sync run waits for
// the member, as [EndingWait] says: its status goes back to waiting. A run
// superseded, or an account gone, records nothing.
func (s *Service) WaitFullSync(ctx context.Context, accountID int64, run Run) error {
	return s.endFullSync(ctx, accountID, func(current SyncState) (SyncState, error) {
		return fullSyncWaiting(current, run)
	})
}

// FailFullSync records that account accountID's full sync run failed with
// failure, now. A run superseded, or an account gone, records nothing.
func (s *Service) FailFullSync(ctx context.Context, accountID int64, run Run, failure Failure) error {
	return s.endFullSync(ctx, accountID, func(current SyncState) (SyncState, error) {
		// Read once the state is locked (package README, "One lock").
		return fullSyncFailed(current, run, failure, s.now().UTC())
	})
}

// endFullSync records the state ended returns for account accountID's
// locked state, and nothing when ended returns [ErrSuperseded] or the
// account is gone.
func (s *Service) endFullSync(ctx context.Context, accountID int64, ended func(SyncState) (SyncState, error)) error {
	_, err := s.storage.UpdateSyncedMail(ctx, accountID, func(current SyncState) (Change, error) {
		state, err := ended(current)
		return Change{State: state}, err
	})
	return endedQuietly(err)
}

// windowStart returns where a full sync's window starts at now: [Window]
// before it, or a second before oldest, the oldest message the copy holds,
// when that is earlier; nil oldest means the copy holds none.
//
// DESIGN: Reaching back lists every message the copy holds and brings each
// current, as a full sync run again after the provider lost the changes
// must.
func windowStart(now time.Time, oldest *time.Time) time.Time {
	since := now.Add(-Window)
	// The pages keep messages received after since, so it sits a second
	// before the oldest one.
	if oldest != nil && !oldest.After(since) {
		return oldest.Add(-time.Second)
	}
	return since
}

// inWindow returns those of messages the provider received after since.
func inWindow(messages []Message, since time.Time) []Message {
	kept := make([]Message, 0, len(messages))
	for _, message := range messages {
		// A provider may list by a coarser time than it stamps, e.g. Gmail's
		// after: in whole seconds, so the window's edge is checked here.
		if message.InternalDate.After(since) {
			kept = append(kept, message)
		}
	}
	return kept
}

// moreEarlier reports whether earlier messages may be left after a batch
// that deleted deleted of them: a short batch means none were.
func moreEarlier(deleted int) bool {
	return deleted == deleteBatch
}

// fullSyncStarted returns current as a new full sync from position leaves
// it: running, at the next generation.
func fullSyncStarted(current SyncState, position string) SyncState {
	current.Status = StatusRunning
	current.Position = position
	current.Generation++
	return current
}

// fullSyncFinished returns current as run's finish at now leaves it:
// complete, synced at now, with no failure. It returns [ErrSuperseded]
// when current is no longer run's.
func fullSyncFinished(current SyncState, run Run, now time.Time) (SyncState, error) {
	if !isRunning(current, run) {
		return SyncState{}, ErrSuperseded
	}
	current.Status = StatusComplete
	current.Failure = ""
	current.FailedAt = nil
	current.LastSyncedAt = &now
	return current, nil
}

// fullSyncWaiting returns current as run, waiting for the member, leaves
// it: back to waiting. It returns [ErrSuperseded] unless run may still end
// current, as fullSyncEnds says.
func fullSyncWaiting(current SyncState, run Run) (SyncState, error) {
	if err := fullSyncEnds(current, run); err != nil {
		return SyncState{}, err
	}
	current.Status = StatusWaiting
	return current, nil
}

// fullSyncFailed returns current as run, failed with failure at now,
// leaves it. It returns [ErrSuperseded] unless run may still end current,
// as fullSyncEnds says.
func fullSyncFailed(current SyncState, run Run, failure Failure, now time.Time) (SyncState, error) {
	if err := fullSyncEnds(current, run); err != nil {
		return SyncState{}, err
	}
	current.Status = StatusFailed
	current.Failure = failure
	current.FailedAt = &now
	return current, nil
}

// fullSyncEnds returns [ErrSuperseded] unless run may end current: current
// is still run's, or run ended before [Service.StartFullSync] gave it a
// generation, which ends the account's state as it is, since one full
// sync runs at a time.
func fullSyncEnds(current SyncState, run Run) error {
	if run.Generation != 0 && !isRunning(current, run) {
		return ErrSuperseded
	}
	return nil
}

// isRunning reports whether state is still run's: its generation, running.
func isRunning(state SyncState, run Run) bool {
	return state.Generation == run.Generation && state.Status == StatusRunning
}
