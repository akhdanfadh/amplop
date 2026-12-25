package mailstore

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
)

// bodiesSince and bodiesFailedSince bound the messages needing bodies in
// these tests, and bodiesFilter keeps them, leaving out spam and trash.
var (
	bodiesSince       = time.Date(2026, 10, 1, 0, 0, 0, 0, time.UTC)
	bodiesFailedSince = time.Date(2026, 11, 11, 0, 0, 0, 0, time.UTC)
	bodiesFilter      = messagecontent.DueFilter{
		Since: bodiesSince, FailedSince: bodiesFailedSince, ExcludedRoles: mailsync.MetadataOnlyRoles(),
	}
)

// saveDated saves a message with providerID, received at, in mailboxes,
// to the account, and returns its ID.
func (s messagePartsTest) saveDated(t *testing.T, providerID string, at time.Time, mailboxes ...string) uuid.UUID {
	t.Helper()
	message := syncedMessage(providerID)
	message.InternalDate = at
	message.MailboxProviderIDs = mailboxes
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{message}})
	return s.messages(t, s.account)[providerID].ID
}

// pendingIDs returns the provider IDs the account's messages needing
// bodies list, up to limit.
func (s messagePartsTest) pendingIDs(t *testing.T, limit int) []string {
	t.Helper()
	pending, err := s.db.MessagesNeedingBodies(t.Context(), s.account, bodiesFilter, limit)
	require.NoError(t, err)
	ids := []string{}
	for _, message := range pending {
		ids = append(ids, message.ProviderID)
	}
	return ids
}

// The messages needing bodies are those in the window, newest first,
// without parts, in no junk or trash mailbox, and not failed lately.
func TestMessagesNeedingBodies(t *testing.T) {
	s := newMessagePartsTest(t)
	day := func(n int) time.Time { return bodiesSince.AddDate(0, 0, n) }
	s.saveDated(t, "old", day(-1), "INBOX")
	s.saveDated(t, "edge", day(0), "INBOX")
	s.saveDated(t, "newest", day(40), "INBOX")
	s.saveDated(t, "unlabelled", day(30))
	s.saveDated(t, "spam", day(30), "SPAM")
	s.saveDated(t, "trash", day(30), "INBOX", "TRASH")
	parts := s.saveDated(t, "parts", day(30), "INBOX")
	failed := s.saveDated(t, "failed", day(30), "INBOX")
	failedLong := s.saveDated(t, "failed-long-ago", day(20), "INBOX")
	_, err := s.db.SaveMessageParts(t.Context(), s.account, parts, storedTree())
	require.NoError(t, err)
	require.NoError(t, s.db.MarkBodyFailed(t.Context(), s.account, failed, bodiesFailedSince))
	require.NoError(t, s.db.MarkBodyFailed(t.Context(), s.account, failedLong, bodiesFailedSince.Add(-time.Second)))
	other := syncedMessage("other-account")
	other.InternalDate = day(10)
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: []mailsync.Message{other}})

	assert.Equal(t, []string{"newest", "unlabelled", "failed-long-ago", "edge"}, s.pendingIDs(t, 10))
	assert.Equal(t, []string{"newest", "unlabelled"}, s.pendingIDs(t, 2))

	// The roles left out are the caller's: without trash, its message is due.
	onlyJunk := bodiesFilter
	onlyJunk.ExcludedRoles = []mailsync.Role{mailsync.RoleJunk}
	pending, err := s.db.MessagesNeedingBodies(t.Context(), s.account, onlyJunk, 10)
	require.NoError(t, err)
	assert.Len(t, pending, 5, "the four, and the one in trash")
}

// An account's bodies are due once its full sync is complete and a message
// needs one, unless it needs a reconnect or its member is deactivated.
func TestAccountsWithDueBodies(t *testing.T) {
	s := newMessagePartsTest(t)
	due := func() []int64 {
		t.Helper()
		accounts, err := s.db.AccountsWithDueBodies(t.Context(), bodiesFilter)
		require.NoError(t, err)
		return accounts
	}
	complete := mailsync.SyncState{Status: mailsync.StatusComplete, Position: "4096", Generation: 1}
	message := s.saveDated(t, "m1", bodiesSince.AddDate(0, 0, 1), "INBOX")
	other := syncedMessage("m2")
	other.InternalDate = bodiesSince.AddDate(0, 0, 1)
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: []mailsync.Message{other}})
	assert.Empty(t, due(), "while the full syncs run")

	s.update(t, s.account, mailsync.Change{State: complete})
	s.update(t, s.other, mailsync.Change{State: complete})
	assert.Equal(t, []int64{min(s.account, s.other), max(s.account, s.other)}, due())

	_, err := s.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", s.other)
	require.NoError(t, err)
	assert.Equal(t, []int64{s.account}, due(), "not an account that needs a reconnect")

	_, err = s.db.SaveMessageParts(t.Context(), s.account, message, storedTree())
	require.NoError(t, err)
	assert.Empty(t, due(), "once every message has its body")

	_, err = s.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = NULL WHERE id = $1", s.other)
	require.NoError(t, err)
	_, err = s.conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", s.member)
	require.NoError(t, err)
	assert.Empty(t, due(), "not a deactivated member's")
}

// An account is due for a message exactly when the fetch would take that
// message, whichever condition decides it.
func TestDueBodiesAgree(t *testing.T) {
	s := newMessagePartsTest(t)
	complete := mailsync.SyncState{Status: mailsync.StatusComplete, Position: "4096", Generation: 1}
	inWindow := bodiesSince.AddDate(0, 0, 1)
	for name, c := range map[string]struct {
		at        time.Time
		mailboxes []string
		failedAt  time.Time // zero for no failed fetch
		parts     bool
		taken     bool
	}{
		"in the window":           {at: inWindow, mailboxes: []string{"INBOX"}, taken: true},
		"at the window's start":   {at: bodiesSince, mailboxes: []string{"INBOX"}, taken: true},
		"before the window":       {at: bodiesSince.Add(-time.Second), mailboxes: []string{"INBOX"}},
		"in no mailbox":           {at: inWindow, taken: true},
		"in junk":                 {at: inWindow, mailboxes: []string{"SPAM"}},
		"in trash too":            {at: inWindow, mailboxes: []string{"INBOX", "TRASH"}},
		"failed at the limit":     {at: inWindow, mailboxes: []string{"INBOX"}, failedAt: bodiesFailedSince},
		"failed before the limit": {at: inWindow, mailboxes: []string{"INBOX"}, failedAt: bodiesFailedSince.Add(-time.Second), taken: true},
		"with its parts saved":    {at: inWindow, mailboxes: []string{"INBOX"}, parts: true},
	} {
		t.Run(name, func(t *testing.T) {
			// Given the account's only message, once its full sync is complete.
			id := s.saveDated(t, name, c.at, c.mailboxes...)
			s.update(t, s.account, mailsync.Change{State: complete})
			t.Cleanup(func() {
				_, err := s.conn.Exec(context.Background(), "DELETE FROM messages WHERE id = $1", id)
				require.NoError(t, err)
			})
			if !c.failedAt.IsZero() {
				require.NoError(t, s.db.MarkBodyFailed(t.Context(), s.account, id, c.failedAt))
			}
			if c.parts {
				_, err := s.db.SaveMessageParts(t.Context(), s.account, id, storedTree())
				require.NoError(t, err)
			}

			// When the due accounts and the messages to fetch are listed.
			due, err := s.db.AccountsWithDueBodies(t.Context(), bodiesFilter)
			require.NoError(t, err)
			pending := s.pendingIDs(t, 10)

			// Then they give one answer.
			if c.taken {
				assert.Equal(t, []int64{s.account}, due)
				assert.Equal(t, []string{name}, pending)
			} else {
				assert.Empty(t, due)
				assert.Empty(t, pending)
			}
		})
	}
}

// An account with more due than one page holds hides no other account,
// whichever of the two a page lists first.
func TestAccountsWithDueBodiesPages(t *testing.T) {
	for name, backlogInHighest := range map[string]bool{
		"the backlog in the highest ID": true,
		"the backlog in the lowest ID":  false,
	} {
		t.Run(name, func(t *testing.T) {
			// Given more than a page due in one account, and one message due
			// in the other, older than all of those.
			s := newMessagePartsTest(t)
			complete := mailsync.SyncState{Status: mailsync.StatusComplete, Position: "4096", Generation: 1}
			lowest, highest := min(s.account, s.other), max(s.account, s.other)
			full, single := lowest, highest
			if backlogInHighest {
				full, single = highest, lowest
			}
			var backlog []mailsync.Message
			for i := range duePage + 1 {
				message := syncedMessage(fmt.Sprintf("backlog-%d", i))
				message.InternalDate = bodiesSince.AddDate(0, 0, 1)
				backlog = append(backlog, message)
			}
			one := syncedMessage("one")
			one.InternalDate = bodiesSince
			s.update(t, full, mailsync.Change{State: complete, Saved: backlog})
			s.update(t, single, mailsync.Change{State: complete, Saved: []mailsync.Message{one}})

			// When the accounts with due bodies are listed.
			due, err := s.db.AccountsWithDueBodies(t.Context(), bodiesFilter)

			// Then both are, in ID order.
			require.NoError(t, err)
			assert.Equal(t, []int64{lowest, highest}, due)
		})
	}
}

// A database that can't be asked is an error, never "nothing due".
func TestAccountsWithDueBodiesUnknown(t *testing.T) {
	for name, table := range map[string]string{
		"the accounts can't be listed":   "connected_accounts",
		"their messages can't be listed": "message_parts",
	} {
		t.Run(name, func(t *testing.T) {
			// Given a message that is due, and a table that is gone.
			s := newMessagePartsTest(t)
			s.saveDated(t, "m1", bodiesSince, "INBOX")
			s.update(t, s.account, mailsync.Change{State: mailsync.SyncState{Status: mailsync.StatusComplete, Position: "4096", Generation: 1}})
			_, err := s.conn.Exec(t.Context(), "ALTER TABLE "+table+" RENAME TO gone")
			require.NoError(t, err)

			// When the accounts with due bodies are listed.
			_, err = s.db.AccountsWithDueBodies(t.Context(), bodiesFilter)

			// Then the error says which table is missing.
			pgErr, ok := errors.AsType[*pgconn.PgError](err)
			require.True(t, ok, "%v", err)
			assert.Equal(t, pgerrcode.UndefinedTable, pgErr.Code)
			assert.Contains(t, pgErr.Message, table)
		})
	}
}

// A failed fetch is recorded on the account's own message only.
func TestMarkBodyFailed(t *testing.T) {
	s := newMessagePartsTest(t)
	message := s.save(t, "m1")[0]
	at := time.Date(2026, 11, 12, 9, 0, 0, 0, time.UTC)

	require.NoError(t, s.db.MarkBodyFailed(t.Context(), s.account, message, at))
	require.NoError(t, s.db.MarkBodyFailed(t.Context(), s.other, message, at.Add(time.Hour)), "another account's")
	require.NoError(t, s.db.MarkBodyFailed(t.Context(), s.account, uuid.New(), at.Add(time.Hour)), "no such message")

	var failedAt time.Time
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT body_failed_at FROM messages WHERE id = $1", message).Scan(&failedAt))
	assert.True(t, at.Equal(failedAt), failedAt)
}
