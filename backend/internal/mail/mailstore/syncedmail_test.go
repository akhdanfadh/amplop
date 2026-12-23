package mailstore

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"slices"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/mailsync"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// syncedMailTest is a migrated database with one member who has two
// connected accounts, each with a sync state that is waiting.
type syncedMailTest struct {
	db   *DB
	conn *pgx.Conn
	// member owns account and other.
	member  int64
	account int64
	other   int64
}

func newSyncedMailTest(t *testing.T) syncedMailTest {
	t.Helper()
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	return syncedMailTest{
		db:      db,
		conn:    conn,
		member:  member,
		account: insertSyncingAccount(t, conn, member, "sub-alex"),
		other:   insertSyncingAccount(t, conn, member, "sub-blair"),
	}
}

// insertSyncingAccount adds userID's Gmail account with subject and its
// waiting sync state, and returns the account's ID.
func insertSyncingAccount(t *testing.T, conn *pgx.Conn, userID int64, subject string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), `
		INSERT INTO connected_accounts (user_id, provider, email, oauth_subject, refresh_token_key_id, refresh_token_ciphertext, color, created_at)
		VALUES ($1, 'gmail', $2 || '@example.com', $2, '1', '\x01', 1, now()) RETURNING id`, userID, subject).Scan(&id))
	_, err := conn.Exec(t.Context(), "INSERT INTO sync_states (connected_account_id, status) VALUES ($1, 'waiting')", id)
	require.NoError(t, err)
	return id
}

// gmailMailboxes are mailboxes as a Gmail account lists them, ordered by
// provider ID.
var gmailMailboxes = []mailsync.Mailbox{
	{ProviderID: "CATEGORY_SOCIAL", Name: "CATEGORY_SOCIAL", Role: mailsync.RoleNone, MadeBy: mailsync.MadeByProvider},
	{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider},
	{ProviderID: "Label_1", Name: "Receipts", Role: mailsync.RoleNone, MadeBy: mailsync.MadeByMember},
	{ProviderID: "SPAM", Name: "SPAM", Role: mailsync.RoleJunk, MadeBy: mailsync.MadeByProvider},
	{ProviderID: "TRASH", Name: "TRASH", Role: mailsync.RoleTrash, MadeBy: mailsync.MadeByProvider},
}

// syncedMessage returns a message with every field set, under providerID,
// in the inbox and Receipts.
func syncedMessage(providerID string) mailsync.Message {
	return mailsync.Message{
		ProviderID:         providerID,
		ThreadID:           "thread-" + providerID,
		InternalDate:       time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC),
		Subject:            "Quarterly report",
		From:               []mailsync.Address{{Name: "Asha K", Address: "asha@example.net"}},
		ReplyTo:            []mailsync.Address{{Address: "reports@example.net"}},
		To:                 []mailsync.Address{{Name: "Member", Address: "member@example.com"}, {Address: "team@example.com"}},
		CC:                 []mailsync.Address{{Name: "undisclosed-recipients:;"}},
		Preview:            "Numbers attached",
		Seen:               true,
		Flagged:            true,
		MailboxProviderIDs: []string{"INBOX", "Label_1"},
		MessageID:          "<report-" + providerID + "@example.net>",
		InReplyTo:          []string{"<request@example.com>"},
		References:         []string{"<thread@example.com>", "<request@example.com>"},
		Version:            1,
	}
}

// running is the state of a full sync of generation that has started.
func running(generation int) mailsync.SyncState {
	return mailsync.SyncState{Status: mailsync.StatusRunning, Position: "4096", Generation: generation}
}

// update writes change to accountID's synced mail, failing the test on an
// error, and returns the state it saved.
func (s syncedMailTest) update(t *testing.T, accountID int64, change mailsync.Change) mailsync.SyncState {
	t.Helper()
	return s.write(t, accountID, change).State
}

// write writes change to accountID's synced mail, failing the test on an
// error, and returns what it wrote.
func (s syncedMailTest) write(t *testing.T, accountID int64, change mailsync.Change) mailsync.Written {
	t.Helper()
	written, err := s.db.UpdateSyncedMail(t.Context(), accountID, func(mailsync.SyncState) (mailsync.Change, error) {
		return change, nil
	})
	require.NoError(t, err)
	return written
}

// withMailboxes gives both accounts [gmailMailboxes].
func (s syncedMailTest) withMailboxes(t *testing.T) syncedMailTest {
	t.Helper()
	s.update(t, s.account, mailsync.Change{State: running(1), Mailboxes: gmailMailboxes})
	s.update(t, s.other, mailsync.Change{State: running(1), Mailboxes: gmailMailboxes})
	return s
}

// messages returns accountID's messages by provider ID, as saved, each
// with its mailboxes' provider IDs in order.
func (s syncedMailTest) messages(t *testing.T, accountID int64) map[string]mailsync.Message {
	t.Helper()
	rows, err := s.conn.Query(t.Context(), `
		SELECT m.id, m.connected_account_id, m.provider_message_id, m.provider_thread_id, m.internal_date, m.subject,
			m.from_addresses, m.reply_to_addresses, m.to_addresses, m.cc_addresses, m.preview, m.seen, m.flagged,
			m.internet_message_id, m.in_reply_to, m.internet_references, m.provider_version,
			array(SELECT mb.provider_mailbox_id FROM message_mailboxes mm JOIN mailboxes mb ON mb.id = mm.mailbox_id
				WHERE mm.message_id = m.id ORDER BY mb.provider_mailbox_id)
		FROM messages m WHERE m.connected_account_id = $1`, accountID)
	require.NoError(t, err)
	defer rows.Close()

	messages := map[string]mailsync.Message{}
	for rows.Next() {
		var m mailsync.Message
		var from, replyTo, to, cc []byte
		var version int64
		require.NoError(t, rows.Scan(&m.ID, &m.AccountID, &m.ProviderID, &m.ThreadID, &m.InternalDate, &m.Subject,
			&from, &replyTo, &to, &cc, &m.Preview, &m.Seen, &m.Flagged, &m.MessageID, &m.InReplyTo, &m.References,
			&version, &m.MailboxProviderIDs))
		m.Version = uint64(version)
		m.InternalDate = m.InternalDate.UTC()
		for _, field := range []struct {
			raw  []byte
			into *[]mailsync.Address
		}{{from, &m.From}, {replyTo, &m.ReplyTo}, {to, &m.To}, {cc, &m.CC}} {
			var addresses []struct{ Name, Address string }
			require.NoError(t, json.Unmarshal(field.raw, &addresses))
			for _, a := range addresses {
				*field.into = append(*field.into, mailsync.Address{Name: a.Name, Address: a.Address})
			}
		}
		messages[m.ProviderID] = m
	}
	require.NoError(t, rows.Err())
	return messages
}

// mailboxes returns accountID's mailboxes, ordered by provider ID.
func (s syncedMailTest) mailboxes(t *testing.T, accountID int64) []mailsync.Mailbox {
	t.Helper()
	rows, err := s.conn.Query(t.Context(), `
		SELECT provider_mailbox_id, name, coalesce(role, ''), made_by FROM mailboxes
		WHERE connected_account_id = $1 ORDER BY provider_mailbox_id`, accountID)
	require.NoError(t, err)
	mailboxes, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (mailsync.Mailbox, error) {
		var m mailsync.Mailbox
		err := row.Scan(&m.ProviderID, &m.Name, &m.Role, &m.MadeBy)
		return m, err
	})
	require.NoError(t, err)
	return mailboxes
}

// mailboxID returns the ID of accountID's mailbox providerID.
func (s syncedMailTest) mailboxID(t *testing.T, accountID int64, providerID string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT id FROM mailboxes WHERE connected_account_id = $1 AND provider_mailbox_id = $2", accountID, providerID).Scan(&id))
	return id
}

// generation returns accountID's saved sync generation, read directly.
func (s syncedMailTest) generation(t *testing.T, accountID int64) int {
	t.Helper()
	var generation int
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT sync_generation FROM sync_states WHERE connected_account_id = $1", accountID).Scan(&generation))
	return generation
}

func TestSyncedMailSaveMessages(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	sent := syncedMessage("m1")

	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{sent, syncedMessage("m2")}})

	saved := s.messages(t, s.account)
	require.Len(t, saved, 2)
	got := saved["m1"]
	assert.NotEqual(t, uuid.Nil(), got.ID)
	assert.NotEqual(t, got.ID, saved["m2"].ID)
	sent.ID = got.ID
	sent.AccountID = s.account
	assert.Equal(t, sent, got)
	assert.Empty(t, s.messages(t, s.other))
}

func TestSyncedMailSaveEmptyLists(t *testing.T) {
	s := newSyncedMailTest(t)
	unlabelled := mailsync.Message{ProviderID: "m1", ThreadID: "t1", InternalDate: time.Date(2026, 11, 2, 0, 0, 0, 0, time.UTC), Version: 2}

	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{unlabelled}})

	got := s.messages(t, s.account)["m1"]
	assert.Empty(t, got.From)
	assert.Empty(t, got.MailboxProviderIDs, "a message with no label is in no mailbox")
	assert.Empty(t, got.References)
	assert.Empty(t, got.MessageID)
	assert.False(t, got.Seen)
}

func TestSyncedMailSaveAgain(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	id := s.messages(t, s.account)["m1"].ID

	again := syncedMessage("m1")
	again.MailboxProviderIDs = []string{"TRASH", "TRASH"}
	again.Seen = false
	again.Subject = "Re: Quarterly report"
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{again}})

	saved := s.messages(t, s.account)
	require.Len(t, saved, 1)
	assert.Equal(t, id, saved["m1"].ID, "a saved message keeps its ID")
	assert.Equal(t, []string{"TRASH"}, saved["m1"].MailboxProviderIDs, "its mailboxes are replaced")
	assert.False(t, saved["m1"].Seen)
	assert.Equal(t, "Re: Quarterly report", saved["m1"].Subject)
}

func TestSyncedMailTwoAccounts(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)

	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})

	assert.NotEqual(t, s.messages(t, s.account)["m1"].ID, s.messages(t, s.other)["m1"].ID)
	var otherAccountMailboxes int
	require.NoError(t, s.conn.QueryRow(t.Context(), `
		SELECT count(*) FROM message_mailboxes mm
		JOIN messages m ON m.id = mm.message_id JOIN mailboxes mb ON mb.id = mm.mailbox_id
		WHERE m.connected_account_id <> mb.connected_account_id`).Scan(&otherAccountMailboxes))
	assert.Equal(t, 0, otherAccountMailboxes, "a message is only ever in its own account's mailboxes")
}

func TestSyncedMailCrossAccount(t *testing.T) {
	// Given another member's account with an inbox, and a message of this
	// account's.
	s := newSyncedMailTest(t).withMailboxes(t)
	stranger := insertSyncingAccount(t, s.conn, insertConnectingMember(t, s.conn, "stranger@example.com"), "sub-casey")
	s.update(t, stranger, mailsync.Change{State: running(1), Mailboxes: gmailMailboxes})
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	message := s.messages(t, s.account)["m1"].ID
	inbox := s.mailboxID(t, stranger, "INBOX")

	// When the message is put in the stranger's inbox, under either account.
	_, underStranger := s.conn.Exec(t.Context(), "INSERT INTO message_mailboxes (connected_account_id, message_id, mailbox_id) VALUES ($1, $2, $3)", stranger, message, inbox)
	_, underOwner := s.conn.Exec(t.Context(), "INSERT INTO message_mailboxes (connected_account_id, message_id, mailbox_id) VALUES ($1, $2, $3)", s.account, message, inbox)

	// Then the database refuses both: the message is not the stranger's,
	// and the mailbox is not the account's.
	assert.Equal(t, refusal{Constraint: "message_mailboxes_connected_account_id_message_id_fkey"}, refusedBy(underStranger))
	assert.Equal(t, refusal{Constraint: "message_mailboxes_connected_account_id_mailbox_id_fkey"}, refusedBy(underOwner))
}

func TestSyncedMailUnknownMailbox(t *testing.T) {
	// Given a saved message, and a Label_9 that only the other account has.
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m0")}})
	s.update(t, s.other, mailsync.Change{State: running(1), Mailboxes: append(slices.Clone(gmailMailboxes), mailsync.Mailbox{ProviderID: "Label_9", Name: "New", MadeBy: mailsync.MadeByMember})})
	before := s.messages(t, s.account)
	unknown := syncedMessage("m1")
	unknown.MailboxProviderIDs = []string{"INBOX", "Label_9"}

	// When a change that also deletes m0 and starts generation 2 saves a
	// message in Label_9.
	_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(mailsync.SyncState) (mailsync.Change, error) {
		return mailsync.Change{State: running(2), Deleted: []string{"m0"}, Saved: []mailsync.Message{unknown}}, nil
	})

	// Then it is refused and none of it is written.
	require.ErrorIs(t, err, mailsync.ErrUnknownMailbox)
	assert.Equal(t, before, s.messages(t, s.account))
	assert.Equal(t, 1, s.generation(t, s.account))
}

func TestSyncedMailNewMailbox(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	message := syncedMessage("m1")
	message.MailboxProviderIDs = []string{"Label_9"}

	s.update(t, s.account, mailsync.Change{
		State:     running(1),
		Mailboxes: append(slices.Clone(gmailMailboxes), mailsync.Mailbox{ProviderID: "Label_9", Name: "New", MadeBy: mailsync.MadeByMember}),
		Saved:     []mailsync.Message{message},
	})

	assert.Equal(t, []string{"Label_9"}, s.messages(t, s.account)["m1"].MailboxProviderIDs)
}

func TestSyncedMailDuplicateSaves(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	inInbox := syncedMessage("m1")
	inInbox.MailboxProviderIDs = []string{"INBOX"}
	inTrash := syncedMessage("m1")
	inTrash.MailboxProviderIDs = []string{"TRASH"}
	inTrash.Subject = "Later"

	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{inInbox, inTrash}})
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: []mailsync.Message{inInbox, inInbox}})

	saved := s.messages(t, s.account)
	require.Len(t, saved, 1)
	assert.Equal(t, "Later", saved["m1"].Subject, "the last save wins")
	assert.Equal(t, []string{"TRASH"}, saved["m1"].MailboxProviderIDs)
	assert.Equal(t, []string{"INBOX"}, s.messages(t, s.other)["m1"].MailboxProviderIDs, "one save given twice is saved once")
}

func TestSyncedMailDelete(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	both := []mailsync.Message{syncedMessage("m1"), syncedMessage("m2")}
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: both})
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: both})

	s.update(t, s.account, mailsync.Change{State: running(1), Deleted: []string{"m1", "unknown"}})

	assert.Equal(t, []string{"m2"}, keys(s.messages(t, s.account)))
	assert.Len(t, s.messages(t, s.other), 2, "another account's message with the same ID stays")
	var memberships int
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT count(*) FROM message_mailboxes").Scan(&memberships))
	assert.Equal(t, 6, memberships, "the deleted message's memberships go with it")
}

func TestSyncedMailDeleteThenSave(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	id := s.messages(t, s.account)["m1"].ID
	change := mailsync.Change{State: running(1), Deleted: []string{"m1"}, Saved: []mailsync.Message{syncedMessage("m1")}}

	s.update(t, s.account, change)
	s.update(t, s.account, change)

	saved := s.messages(t, s.account)
	assert.Equal(t, []string{"m1"}, keys(saved), "a save wins over a delete")
	assert.Equal(t, id, saved["m1"].ID, "and keeps the message's ID however often it repeats")
}

func TestSyncedMailDeleteEarlier(t *testing.T) {
	// Given generation 1 saved three messages, and another account's from
	// the same generation number.
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{
		syncedMessage("gone-1"), syncedMessage("gone-2"), syncedMessage("kept"),
	}})
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("theirs")}})
	kept := s.messages(t, s.account)["kept"].ID

	// When generation 2 saves one of them in the same change that deletes
	// one earlier message, then deletes up to five more, then more again.
	first := s.write(t, s.account, mailsync.Change{State: running(2), Saved: []mailsync.Message{syncedMessage("kept")}, DeleteEarlier: 1})
	afterFirst := len(s.messages(t, s.account))
	second := s.write(t, s.account, mailsync.Change{State: running(2), DeleteEarlier: 5})
	third := s.write(t, s.account, mailsync.Change{State: running(2), DeleteEarlier: 5})

	// Then each change deletes at most its number of the ones generation 2
	// did not save, and says how many; the saved one keeps its ID.
	assert.Equal(t, []int{1, 1, 0}, []int{first.EarlierDeleted, second.EarlierDeleted, third.EarlierDeleted})
	assert.Equal(t, 2, afterFirst)
	saved := s.messages(t, s.account)
	assert.Equal(t, []string{"kept"}, keys(saved))
	assert.Equal(t, kept, saved["kept"].ID)
	assert.Equal(t, []string{"theirs"}, keys(s.messages(t, s.other)))
}

// A message a change both saves and finds earlier is kept, with its ID:
// the earlier generations' sweep runs after the change's saves.
func TestSyncedMailSweepAfterSave(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("kept")}})
	kept := s.messages(t, s.account)["kept"].ID

	written := s.write(t, s.account, mailsync.Change{State: running(2), Saved: []mailsync.Message{syncedMessage("kept")}, DeleteEarlier: 1000})

	assert.Equal(t, 0, written.EarlierDeleted)
	assert.Equal(t, kept, s.messages(t, s.account)["kept"].ID)
}

func TestSyncedMailMailboxes(t *testing.T) {
	s := newSyncedMailTest(t)

	s.update(t, s.account, mailsync.Change{State: running(1), Mailboxes: gmailMailboxes})

	assert.Equal(t, gmailMailboxes, s.mailboxes(t, s.account))
	assert.Empty(t, s.mailboxes(t, s.other))
}

func TestSyncedMailMailboxRename(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	receipts := s.mailboxID(t, s.account, "Label_1")
	renamed := []mailsync.Mailbox{
		{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider},
		{ProviderID: "Label_1", Name: "Bills", Role: mailsync.RoleNone, MadeBy: mailsync.MadeByMember},
	}

	s.update(t, s.account, mailsync.Change{State: running(1), Mailboxes: renamed})

	assert.Equal(t, renamed, s.mailboxes(t, s.account))
	assert.Equal(t, receipts, s.mailboxID(t, s.account, "Label_1"), "a renamed mailbox keeps its ID")
	assert.Equal(t, []string{"INBOX", "Label_1"}, s.messages(t, s.account)["m1"].MailboxProviderIDs)
}

func TestSyncedMailMailboxesKept(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)

	s.update(t, s.account, mailsync.Change{State: running(1)})

	assert.Equal(t, gmailMailboxes, s.mailboxes(t, s.account), "nil mailboxes keep the saved ones")
}

func TestSyncedMailMailboxUnlisted(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	inboxOnly := []mailsync.Mailbox{{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider}}

	s.update(t, s.account, mailsync.Change{State: running(1), Mailboxes: inboxOnly})

	assert.Equal(t, inboxOnly, s.mailboxes(t, s.account))
	assert.Equal(t, []string{"INBOX"}, s.messages(t, s.account)["m1"].MailboxProviderIDs, "the message stays in its other mailboxes")
	assert.Equal(t, gmailMailboxes, s.mailboxes(t, s.other))
}

func TestSyncedMailMailboxesEmpty(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})

	s.update(t, s.account, mailsync.Change{State: running(1), Mailboxes: []mailsync.Mailbox{}})

	assert.Empty(t, s.mailboxes(t, s.account), "an empty list deletes them all")
	assert.Empty(t, s.messages(t, s.account)["m1"].MailboxProviderIDs)
	assert.Equal(t, gmailMailboxes, s.mailboxes(t, s.other))
}

func TestSyncedMailState(t *testing.T) {
	s := newSyncedMailTest(t)
	at := time.Date(2026, 11, 9, 10, 0, 0, 0, time.UTC)
	complete := mailsync.SyncState{
		AccountID:    s.other, // ignored
		Status:       mailsync.StatusComplete,
		Position:     "18446744073709551615",
		Generation:   3,
		LastSyncedAt: &at,
	}

	saved := s.update(t, s.account, mailsync.Change{State: complete})

	complete.AccountID = s.account
	assert.Equal(t, complete, saved)
	var seen mailsync.SyncState
	_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
		seen = current
		return mailsync.Change{State: current}, nil
	})
	require.NoError(t, err)
	assert.Equal(t, complete, seen, "update gets the saved state")
}

func TestSyncedMailStateWaiting(t *testing.T) {
	s := newSyncedMailTest(t)

	var seen mailsync.SyncState
	_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
		seen = current
		return mailsync.Change{State: current}, nil
	})
	require.NoError(t, err)

	assert.Equal(t, mailsync.SyncState{AccountID: s.account, Status: mailsync.StatusWaiting}, seen)
}

func TestSyncedMailStateFailed(t *testing.T) {
	s := newSyncedMailTest(t)
	at := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	failed := mailsync.SyncState{Status: mailsync.StatusFailed, Generation: 1, Failure: mailsync.FailureTokenUnreadable, FailedAt: &at}

	s.update(t, s.account, mailsync.Change{State: failed})

	failed.AccountID = s.account
	assert.Equal(t, failed, s.state(t))
}

// A complete account keeps a failed poll's failure: the full sync's status
// and the last sync's failure are apart.
func TestSyncedMailStatePollFailed(t *testing.T) {
	s := newSyncedMailTest(t)
	at := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	complete := mailsync.SyncState{Status: mailsync.StatusComplete, Position: "4096", Generation: 1, Failure: mailsync.FailureProvider, FailedAt: &at}

	s.update(t, s.account, mailsync.Change{State: complete})

	complete.AccountID = s.account
	assert.Equal(t, complete, s.state(t))
}

// state returns the account's saved sync state, read without a change.
func (s syncedMailTest) state(t *testing.T) mailsync.SyncState {
	t.Helper()
	var state mailsync.SyncState
	_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
		state = current
		return mailsync.Change{State: current}, nil
	})
	require.NoError(t, err)
	return state
}

// A position comes back as the provider wrote it, and an empty one clears
// it.
func TestSyncedMailPosition(t *testing.T) {
	s := newSyncedMailTest(t)
	for _, position := range []string{
		"0",
		`{"INBOX":{"uidvalidity":3857529045,"highestmodseq":90060115205545359}}`,
		"https://graph.microsoft.com/v1.0/me/mailFolders/inbox/messages/delta?$deltatoken=" + strings.Repeat("x", 2048),
		"",
	} {
		state := mailsync.SyncState{Status: mailsync.StatusRunning, Position: position, Generation: 1}

		s.update(t, s.account, mailsync.Change{State: state})

		var seen mailsync.SyncState
		_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
			seen = current
			return mailsync.Change{State: current}, nil
		})
		require.NoError(t, err)
		assert.Equal(t, position, seen.Position)
	}
}

func TestSyncedMailStateRange(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	for name, state := range map[string]mailsync.SyncState{
		"a generation past int32": {Status: mailsync.StatusRunning, Generation: math.MaxInt32 + 1},
		"a negative generation":   {Status: mailsync.StatusRunning, Generation: -1},
	} {
		t.Run(name, func(t *testing.T) {
			_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(mailsync.SyncState) (mailsync.Change, error) {
				return mailsync.Change{State: state, Saved: []mailsync.Message{syncedMessage("m1")}}, nil
			})

			require.ErrorIs(t, err, errStateRange)
			assert.Empty(t, s.messages(t, s.account), "the change writes nothing")
		})
	}
}

func TestSyncedMailNotFound(t *testing.T) {
	s := newSyncedMailTest(t)
	_, err := s.conn.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", s.account)
	require.NoError(t, err)

	called := false
	_, err = s.db.UpdateSyncedMail(t.Context(), s.account, func(mailsync.SyncState) (mailsync.Change, error) {
		called = true
		return mailsync.Change{}, nil
	})

	require.ErrorIs(t, err, mailsync.ErrNotFound)
	assert.False(t, called)
}

func TestSyncedMailUpdateError(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	refused := errors.New("refused")

	_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(mailsync.SyncState) (mailsync.Change, error) {
		return mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}}, refused
	})

	require.ErrorIs(t, err, refused)
	assert.Empty(t, s.messages(t, s.account))
}

// A write during another write of the account waits for it, and decides
// on the state it saved.
func TestSyncedMailWritesOneAfterAnother(t *testing.T) {
	s := newSyncedMailTest(t)
	finish := postgrestest.HoldInCallback(t, s.conn, func(pause func() error) error {
		_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
			current.Generation++
			return mailsync.Change{State: current}, pause()
		})
		return err
	})

	// Each write counts one more generation than the state it was given.
	second := postgrestest.Blocked(t, s.conn, func() error {
		_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
			current.Generation++
			return mailsync.Change{State: current}, nil
		})
		return err
	}, "the second write waits for the first")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, second))
	assert.Equal(t, 2, s.generation(t, s.account), "the second write saw the first's")
	assert.Zero(t, s.generation(t, s.other), "the other account's state is untouched")
}

func TestSyncedMailDisconnect(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})

	_, err := s.conn.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", s.account)
	require.NoError(t, err)

	var left int
	require.NoError(t, s.conn.QueryRow(t.Context(), `
		SELECT (SELECT count(*) FROM messages) + (SELECT count(*) FROM message_mailboxes)
			+ (SELECT count(*) FROM mailboxes WHERE connected_account_id = $1)
			+ (SELECT count(*) FROM sync_states WHERE connected_account_id = $1)`, s.account).Scan(&left))
	assert.Equal(t, 0, left)
	assert.Len(t, s.mailboxes(t, s.other), len(gmailMailboxes))
}

// A disconnect while a write holds the account's sync state waits for the
// write, then deletes everything: the write's saves lock only rows under the
// sync state it holds, so neither deadlocks the other.
func TestSyncedMailWriteDisconnect(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	ctx := t.Context()
	var disconnected <-chan error

	_, writeErr := s.db.UpdateSyncedMail(ctx, s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
		// The write holds the sync state; the disconnect starts and waits.
		disconnected = postgrestest.Blocked(t, s.db.pool, func() error {
			_, err := s.db.pool.Exec(ctx, "DELETE FROM connected_accounts WHERE id = $1", s.account)
			return err
		}, "the disconnect waits for the write")
		// Saving a message checks the sync state it belongs to, which the
		// write holds. Checking the account's row, which the disconnect
		// holds, would deadlock.
		return mailsync.Change{State: current, Saved: []mailsync.Message{syncedMessage("m1")}}, nil
	})

	require.NoError(t, writeErr)
	require.NoError(t, postgrestest.Receive(t, disconnected))
	var left int
	require.NoError(t, s.conn.QueryRow(ctx, `
		SELECT (SELECT count(*) FROM messages WHERE connected_account_id = $1)
			+ (SELECT count(*) FROM sync_states WHERE connected_account_id = $1)`, s.account).Scan(&left))
	assert.Equal(t, 0, left)
}

// Each change storage refuses differs from one it accepts by one fault,
// and names the rule that refuses it: a constraint, or the Go check made
// before the write, for a value SQL cannot hold or would skip.
func TestSyncedMailChecks(t *testing.T) {
	s := newSyncedMailTest(t)
	failedAt := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	// accepted returns a change storage accepts: a running state, one
	// mailbox, and one message.
	accepted := func() mailsync.Change {
		return mailsync.Change{
			State:     running(1),
			Mailboxes: []mailsync.Mailbox{{ProviderID: "INBOX", Name: "INBOX", Role: mailsync.RoleInbox, MadeBy: mailsync.MadeByProvider}},
			Saved:     []mailsync.Message{{ProviderID: "m1", ThreadID: "t1", InternalDate: time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC), Version: 1}},
		}
	}
	write := func(t *testing.T, change mailsync.Change) error {
		_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(mailsync.SyncState) (mailsync.Change, error) {
			return change, nil
		})
		return err
	}

	t.Run("accepted without a fault", func(t *testing.T) {
		require.NoError(t, write(t, accepted()))
	})
	for name, c := range map[string]struct {
		fault func(*mailsync.Change)
		// constraint is the constraint that refuses the change, or err the
		// Go check that does.
		constraint string
		err        error
	}{
		"failed without a failure": {
			fault:      func(change *mailsync.Change) { change.State.Status = mailsync.StatusFailed },
			constraint: "sync_states_failed_failure",
		},
		"a failure without its time": {
			fault:      func(change *mailsync.Change) { change.State.Failure = mailsync.FailureInternal },
			constraint: "sync_states_failure_time",
		},
		"a time without a failure": {
			fault:      func(change *mailsync.Change) { change.State.FailedAt = &failedAt },
			constraint: "sync_states_failure_time",
		},
		"a negative delete": {
			fault: func(change *mailsync.Change) { change.DeleteEarlier = -1 },
			err:   errStateRange,
		},
		"an unknown status": {
			fault:      func(change *mailsync.Change) { change.State.Status = "paused" },
			constraint: "sync_states_status_check",
		},
		"a save before a full sync": {
			fault:      func(change *mailsync.Change) { change.State = mailsync.SyncState{Status: mailsync.StatusWaiting} },
			constraint: "messages_sync_generation_check",
		},
		"a message without an ID": {
			fault:      func(change *mailsync.Change) { change.Saved[0].ProviderID = "" },
			constraint: "messages_provider_message_id_check",
		},
		"a save without a version": {
			fault: func(change *mailsync.Change) { change.Saved[0].Version = 0 },
			err:   errVersionRange,
		},
		"an update without a version": {
			fault: func(change *mailsync.Change) { change.Updated = []mailsync.MessageUpdate{{ProviderID: "m1"}} },
			err:   errVersionRange,
		},
		"a version past a bigint": {
			fault: func(change *mailsync.Change) {
				change.Updated = []mailsync.MessageUpdate{{ProviderID: "m1", Version: math.MaxInt64 + 1}}
			},
			err: errVersionRange,
		},
		"a mailbox without an ID": {
			fault:      func(change *mailsync.Change) { change.Mailboxes[0].ProviderID = "" },
			constraint: "mailboxes_provider_mailbox_id_check",
		},
		"an unknown role": {
			fault:      func(change *mailsync.Change) { change.Mailboxes[0].Role = "starred" },
			constraint: "mailboxes_role_check",
		},
		"a mailbox without its maker": {
			fault:      func(change *mailsync.Change) { change.Mailboxes[0].MadeBy = "" },
			constraint: "mailboxes_made_by_check",
		},
	} {
		t.Run(name, func(t *testing.T) {
			change := accepted()
			c.fault(&change)

			err := write(t, change)

			if c.err != nil {
				require.ErrorIs(t, err, c.err)
				return
			}
			assert.Equal(t, refusal{Constraint: c.constraint}, refusedBy(err))
		})
	}

	// A save's version of 0 is refused twice: by the Go check above, which
	// runs first, and by the column, which holds for every writer.
	t.Run("a stored version of 0", func(t *testing.T) {
		_, err := s.conn.Exec(t.Context(), `INSERT INTO messages (connected_account_id, provider_message_id, provider_thread_id,
			internal_date, subject, from_addresses, reply_to_addresses, to_addresses, cc_addresses, preview, seen, flagged,
			provider_version, internet_message_id, in_reply_to, internet_references, sync_generation)
			VALUES ($1, 'm2', 't2', now(), '', '[]', '[]', '[]', '[]', '', false, false, 0, '', '{}', '{}', 1)`, s.account)

		assert.Equal(t, refusal{Constraint: "messages_provider_version_check"}, refusedBy(err))
	})
}

// keys returns the keys of byID, e.g. messages' provider IDs, sorted.
func keys[V any](byID map[string]V) []string {
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// An update replaces a stored message's mailboxes and flags and nothing
// else; one for a message the account does not have, or another account's,
// is skipped, and the last of two for one message wins.
func TestSyncedMailUpdated(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1"), syncedMessage("m2")}})
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("theirs")}})
	before := s.messages(t, s.account)

	s.update(t, s.account, mailsync.Change{State: running(1), Updated: []mailsync.MessageUpdate{
		{ProviderID: "m1", MailboxProviderIDs: []string{"INBOX"}, Seen: true, Version: 2},
		{ProviderID: "m2", MailboxProviderIDs: []string{"TRASH", "TRASH"}, Version: 2},
		{ProviderID: "m1", MailboxProviderIDs: []string{"Label_1"}, Seen: false, Flagged: true, Version: 2},
		{ProviderID: "never-stored", MailboxProviderIDs: []string{"INBOX"}, Version: 2},
		{ProviderID: "theirs", MailboxProviderIDs: []string{"SPAM"}, Version: 2},
	}})

	after := s.messages(t, s.account)
	assert.Equal(t, []string{"m1", "m2"}, keys(after))
	want := before["m1"]
	want.MailboxProviderIDs = []string{"Label_1"}
	want.Seen = false
	want.Flagged = true
	want.Version = 2
	assert.Equal(t, want, after["m1"])
	assert.Equal(t, []string{"TRASH"}, after["m2"].MailboxProviderIDs)
	assert.False(t, after["m2"].Seen)
	assert.False(t, after["m2"].Flagged)
	assert.Equal(t, []string{"INBOX", "Label_1"}, s.messages(t, s.other)["theirs"].MailboxProviderIDs)
}

// An update read at an older version than the stored message's is
// skipped, flags, mailboxes, and conversation alike, so a late write never
// undoes a newer one; one at the same version or newer is written. A save
// is written whatever its version: the poll after a full sync starts
// before it and brings anything newer back.
func TestSyncedMailUpdateStale(t *testing.T) {
	// Given a message stored at version 5.
	s := newSyncedMailTest(t).withMailboxes(t)
	stored := syncedMessage("m1")
	stored.Version = 5
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{stored}})
	before := s.messages(t, s.account)["m1"]
	conversation := s.conversations(t, s.account)["thread-m1"]

	// When an update read at version 4 arrives.
	s.update(t, s.account, mailsync.Change{State: running(1), Updated: []mailsync.MessageUpdate{
		{ProviderID: "m1", MailboxProviderIDs: []string{"TRASH"}, Version: 4},
	}})

	// Then nothing changes.
	assert.Equal(t, before, s.messages(t, s.account)["m1"])
	assert.Equal(t, conversation, s.conversations(t, s.account)["thread-m1"])

	// When updates at version 5, then 6, arrive, then a save at 3.
	s.update(t, s.account, mailsync.Change{State: running(1), Updated: []mailsync.MessageUpdate{
		{ProviderID: "m1", MailboxProviderIDs: []string{"INBOX"}, Seen: true, Version: 5},
	}})
	same := s.messages(t, s.account)["m1"]
	s.update(t, s.account, mailsync.Change{State: running(1), Updated: []mailsync.MessageUpdate{
		{ProviderID: "m1", MailboxProviderIDs: []string{"TRASH"}, Version: 6},
	}})
	newer := s.messages(t, s.account)["m1"]
	older := syncedMessage("m1")
	older.Version = 3
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{older}})

	// Then each is written.
	assert.Equal(t, []string{"INBOX"}, same.MailboxProviderIDs)
	assert.Equal(t, []string{"TRASH"}, newer.MailboxProviderIDs)
	assert.Equal(t, uint64(6), newer.Version)
	assert.Equal(t, uint64(3), s.messages(t, s.account)["m1"].Version)
}

// An update to no mailbox leaves the message in none.
func TestSyncedMailUpdateEmpty(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})

	s.update(t, s.account, mailsync.Change{State: running(1), Updated: []mailsync.MessageUpdate{{ProviderID: "m1", Seen: true, Version: 2}}})

	assert.Empty(t, s.messages(t, s.account)["m1"].MailboxProviderIDs)
}

// An update naming a mailbox the account lacks writes nothing.
func TestSyncedMailUpdateUnknown(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	before := s.messages(t, s.account)

	_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(mailsync.SyncState) (mailsync.Change, error) {
		return mailsync.Change{State: running(1), Updated: []mailsync.MessageUpdate{
			{ProviderID: "m1", MailboxProviderIDs: []string{"Label_new"}, Seen: false, Version: 2},
		}}, nil
	})

	require.ErrorIs(t, err, mailsync.ErrUnknownMailbox)
	assert.Equal(t, before, s.messages(t, s.account))
}

// SyncState reads what the last change saved.
func TestSyncState(t *testing.T) {
	s := newSyncedMailTest(t)
	at := time.Date(2026, 11, 10, 9, 30, 0, 0, time.UTC)
	want := mailsync.SyncState{Status: mailsync.StatusComplete, Position: "4096", Generation: 2, LastSyncedAt: &at}
	s.update(t, s.account, mailsync.Change{State: want})

	got, err := s.db.SyncState(t.Context(), s.account)

	require.NoError(t, err)
	want.AccountID = s.account
	assert.Equal(t, want, got)
	_, err = s.db.SyncState(t.Context(), s.account+100)
	require.ErrorIs(t, err, mailsync.ErrNotFound)
}

// The oldest message is the account's own, and none is reported for an
// account without messages.
func TestOldestMessage(t *testing.T) {
	s := newSyncedMailTest(t).withMailboxes(t)
	older := syncedMessage("older")
	older.InternalDate = older.InternalDate.Add(-48 * time.Hour)
	s.update(t, s.other, mailsync.Change{State: running(1), Saved: []mailsync.Message{older}})

	_, none, err := s.db.OldestMessage(t.Context(), s.account)
	require.NoError(t, err)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1"), syncedMessage("m2")}})
	oldest, found, err := s.db.OldestMessage(t.Context(), s.account)
	require.NoError(t, err)

	assert.False(t, none)
	assert.True(t, found)
	assert.Equal(t, syncedMessage("m1").InternalDate, oldest, "another account's older message is not this one's")
}

// Due syncs are the complete, waiting, running, and long-failed accounts
// whose member is active and which need no reconnect.
func TestDueSyncs(t *testing.T) {
	s := newSyncedMailTest(t)
	member := insertConnectingMember(t, s.conn, "second@example.com")
	deactivated := insertConnectingMember(t, s.conn, "gone@example.com")
	failedAt := time.Date(2026, 11, 10, 8, 0, 0, 0, time.UTC)
	states := map[string]mailsync.SyncState{
		"complete":      {Status: mailsync.StatusComplete, Position: "100", Generation: 1, Failure: mailsync.FailureProvider, FailedAt: &failedAt},
		"waiting":       {Status: mailsync.StatusWaiting},
		"running":       {Status: mailsync.StatusRunning, Generation: 1},
		"failed long":   {Status: mailsync.StatusFailed, Generation: 1, Failure: mailsync.FailureProvider, FailedAt: &failedAt},
		"failed recent": {Status: mailsync.StatusFailed, Generation: 1, Failure: mailsync.FailureProvider, FailedAt: new(failedAt.Add(time.Minute))},
		"reconnect":     {Status: mailsync.StatusComplete, Position: "100", Generation: 1},
		"deactivated":   {Status: mailsync.StatusComplete, Position: "100", Generation: 1},
	}
	ids := map[string]int64{}
	for name, state := range states {
		owner := member
		if name == "deactivated" {
			owner = deactivated
		}
		ids[name] = insertSyncingAccount(t, s.conn, owner, "sub-"+strings.ReplaceAll(name, " ", "-"))
		s.update(t, ids[name], mailsync.Change{State: state})
	}
	_, err := s.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", ids["reconnect"])
	require.NoError(t, err)
	_, err = s.conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", deactivated)
	require.NoError(t, err)

	due, err := s.db.DueSyncs(t.Context(), failedAt)

	require.NoError(t, err)
	want := []mailsync.DueSync{
		{AccountID: s.account, Status: mailsync.StatusWaiting},
		{AccountID: s.other, Status: mailsync.StatusWaiting},
		{AccountID: ids["complete"], Status: mailsync.StatusComplete, Position: "100", Failure: mailsync.FailureProvider},
		{AccountID: ids["waiting"], Status: mailsync.StatusWaiting},
		{AccountID: ids["running"], Status: mailsync.StatusRunning},
		{AccountID: ids["failed long"], Status: mailsync.StatusFailed, Failure: mailsync.FailureProvider},
	}
	slices.SortFunc(want, func(a, b mailsync.DueSync) int { return int(a.AccountID - b.AccountID) })
	assert.Equal(t, want, due)
}

// A probe that found an account's position unchanged records its time on
// that account alone, only while it is complete at that position with no
// failure, and only forward.
func TestConfirmSynced(t *testing.T) {
	s := newSyncedMailTest(t)
	member := insertConnectingMember(t, s.conn, "second@example.com")
	before := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	probed := before.Add(time.Minute)
	states := map[string]mailsync.SyncState{
		"quiet":    {Status: mailsync.StatusComplete, Position: "100", Generation: 1, LastSyncedAt: &before},
		"moved":    {Status: mailsync.StatusComplete, Position: "150", Generation: 1, LastSyncedAt: &before},
		"failure":  {Status: mailsync.StatusComplete, Position: "100", Generation: 1, LastSyncedAt: &before, Failure: mailsync.FailureProvider, FailedAt: &before},
		"running":  {Status: mailsync.StatusRunning, Position: "100", Generation: 2, LastSyncedAt: &before},
		"later":    {Status: mailsync.StatusComplete, Position: "100", Generation: 1, LastSyncedAt: new(probed.Add(time.Second))},
		"no time":  {Status: mailsync.StatusComplete, Position: "100", Generation: 1},
		"untested": {Status: mailsync.StatusComplete, Position: "100", Generation: 1, LastSyncedAt: &before},
	}
	ids := map[string]int64{}
	for name, state := range states {
		ids[name] = insertSyncingAccount(t, s.conn, member, "sub-"+strings.ReplaceAll(name, " ", "-"))
		s.update(t, ids[name], mailsync.Change{State: state})
	}

	for name, id := range ids {
		if name != "untested" {
			require.NoError(t, s.db.ConfirmSynced(t.Context(), mailsync.Confirmed{AccountID: id, Position: "100", At: probed}))
		}
	}

	want := map[string]time.Time{
		"quiet": probed, "moved": before, "failure": before, "running": before,
		"later": probed.Add(time.Second), "no time": probed, "untested": before,
	}
	for name, at := range want {
		state, err := s.db.SyncState(t.Context(), ids[name])
		require.NoError(t, err)
		require.NotNil(t, state.LastSyncedAt, name)
		assert.Equal(t, at, *state.LastSyncedAt, name)
	}
}

// A running full sync's progress counts the messages its generation saved;
// an account without a sync state has no report.
func TestSyncReport(t *testing.T) {
	// Given an account running a full sync, an account whose sync is
	// complete, at the same generation, and an ID with no sync state.
	s := newSyncedMailTest(t).withMailboxes(t)
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1"), syncedMessage("m2")}})
	s.update(t, s.account, mailsync.Change{State: running(2), Saved: []mailsync.Message{syncedMessage("m2"), syncedMessage("m3"), syncedMessage("m4")}})
	// A flag update leaves a message's generation, so m1 still counts for
	// the earlier one.
	s.update(t, s.account, mailsync.Change{State: running(2), Updated: []mailsync.MessageUpdate{{ProviderID: "m1", Seen: true, MailboxProviderIDs: []string{"INBOX"}, Version: 2}}})
	failedAt := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	complete := mailsync.SyncState{Status: mailsync.StatusComplete, Position: "100", Generation: 2, LastSyncedAt: &failedAt, Failure: mailsync.FailureProvider, FailedAt: &failedAt}
	s.update(t, s.other, mailsync.Change{State: complete, Saved: []mailsync.Message{syncedMessage("m1")}})

	for name, c := range map[string]struct {
		accountID int64
		want      mailsync.Report
		err       error
	}{
		"a running sync counts its generation's messages": {
			accountID: s.account,
			want:      mailsync.Report{AccountID: s.account, Status: mailsync.StatusRunning, MessagesSoFar: 3},
		},
		"a complete sync has its times and failure": {
			accountID: s.other,
			want:      mailsync.Report{AccountID: s.other, Status: mailsync.StatusComplete, Failure: mailsync.FailureProvider, FailedAt: &failedAt, LastSyncedAt: &failedAt},
		},
		"no sync state is not found": {accountID: s.other + 100, err: mailsync.ErrNotFound},
	} {
		t.Run(name, func(t *testing.T) {
			// When the account's report is read.
			report, err := s.db.Report(t.Context(), c.accountID)

			// Then it is the account's own, or not found.
			require.ErrorIs(t, err, c.err)
			assert.Equal(t, c.want, report)
		})
	}
}

// A member's reports are of their own accounts alone.
func TestMemberSyncReports(t *testing.T) {
	// Given two members with accounts: the first's one is running a full
	// sync whose second generation has saved one message, and their other is
	// complete, with a message of the same generation.
	s := newSyncedMailTest(t).withMailboxes(t)
	blair := insertConnectingMember(t, s.conn, "blair@example.com")
	insertSyncingAccount(t, s.conn, blair, "sub-casey")
	s.update(t, s.account, mailsync.Change{State: running(1), Saved: []mailsync.Message{syncedMessage("m1")}})
	s.update(t, s.account, mailsync.Change{State: running(2), Saved: []mailsync.Message{syncedMessage("m2")}})
	complete := mailsync.SyncState{Status: mailsync.StatusComplete, Position: "100", Generation: 2}
	s.update(t, s.other, mailsync.Change{State: complete, Saved: []mailsync.Message{syncedMessage("m1")}})

	// When the first member's reports are read.
	reports, err := s.db.MemberReports(t.Context(), memberid.From(s.member))

	// Then they are that member's two, only the running sync's with progress.
	require.NoError(t, err)
	assert.ElementsMatch(t, []mailsync.Report{
		{AccountID: s.account, Status: mailsync.StatusRunning, MessagesSoFar: 1},
		{AccountID: s.other, Status: mailsync.StatusComplete},
	}, reports)
}

// A read of reports that fails says so, rather than that the account has no
// sync state or the member no accounts.
func TestSyncReportsReadFailed(t *testing.T) {
	// Given a caller that has left, so every read fails.
	s := newSyncedMailTest(t)
	ctx, leave := context.WithCancel(t.Context())
	leave()

	for name, read := range map[string]func() error{
		"one account's report": func() error {
			_, err := s.db.Report(ctx, s.account)
			return err
		},
		"a member's reports": func() error {
			_, err := s.db.MemberReports(ctx, memberid.From(s.member))
			return err
		},
	} {
		t.Run(name, func(t *testing.T) {
			// When the reports are read.
			err := read()

			// Then the failure is returned.
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

// A request records its time and saves the account's sync job; a second,
// while the first job waits, finds the first time and keeps the one job.
func TestRequestSync(t *testing.T) {
	s := newSyncedMailTest(t)
	first := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	second := first.Add(time.Minute)

	var found []mailsync.SyncRequest
	request := func(at time.Time) func(mailsync.SyncRequest) (time.Time, error) {
		return func(r mailsync.SyncRequest) (time.Time, error) {
			found = append(found, r)
			return at, nil
		}
	}
	firstReport, err := s.db.RequestSync(t.Context(), memberid.From(s.member), s.account, request(first))
	require.NoError(t, err)
	secondReport, err := s.db.RequestSync(t.Context(), memberid.From(s.member), s.account, request(second))
	require.NoError(t, err)

	assert.Equal(t, []mailsync.SyncRequest{{}, {RequestedAt: &first}}, found)
	assert.Equal(t, mailsync.Report{AccountID: s.account, Status: mailsync.StatusWaiting, RequestedAt: &first}, firstReport)
	assert.Equal(t, &second, secondReport.RequestedAt)
	rows, err := s.conn.Query(t.Context(), "SELECT deduplication_id FROM dbos.workflow_status WHERE name = 'amplop.sync'")
	require.NoError(t, err)
	jobs, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	assert.Equal(t, []string{"sync-" + strconv.FormatInt(s.account, 10)}, jobs, "the account's, and none for the other")
}

// A request finds that the account needs reconnecting.
func TestRequestSyncNeedsReconnect(t *testing.T) {
	s := newSyncedMailTest(t)
	_, err := s.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", s.account)
	require.NoError(t, err)

	var found mailsync.SyncRequest
	refused := errors.New("refused")
	_, err = s.db.RequestSync(t.Context(), memberid.From(s.member), s.account, func(r mailsync.SyncRequest) (time.Time, error) {
		found = r
		return time.Time{}, refused
	})

	require.ErrorIs(t, err, refused)
	assert.True(t, found.NeedsReconnect)
	report, err := s.db.Report(t.Context(), s.account)
	require.NoError(t, err)
	assert.Nil(t, report.RequestedAt, "a refused request writes nothing")
	assert.Zero(t, savedJobs(t, s.conn, "amplop.sync"))
}

// A request during another request for the account waits for it, and
// finds the time it recorded.
func TestRequestSyncDuringRequest(t *testing.T) {
	s := newSyncedMailTest(t)
	first := time.Date(2026, 11, 11, 9, 0, 0, 0, time.UTC)
	finish := postgrestest.HoldInCallback(t, s.conn, func(pause func() error) error {
		_, err := s.db.RequestSync(t.Context(), memberid.From(s.member), s.account, func(mailsync.SyncRequest) (time.Time, error) {
			return first, pause()
		})
		return err
	})

	var found mailsync.SyncRequest
	second := postgrestest.Blocked(t, s.conn, func() error {
		_, err := s.db.RequestSync(t.Context(), memberid.From(s.member), s.account, func(r mailsync.SyncRequest) (time.Time, error) {
			found = r
			return first.Add(time.Minute), nil
		})
		return err
	}, "the second request waits for the first")
	require.NoError(t, finish())

	require.NoError(t, postgrestest.Receive(t, second))
	assert.Equal(t, mailsync.SyncRequest{RequestedAt: &first}, found)
}

// A request during a disconnect of the account waits for it, then finds
// the account gone, before request is called.
func TestRequestSyncDuringDisconnect(t *testing.T) {
	// Given a disconnect that has deleted the account and not committed,
	// imitating DeleteConnectedAccount's delete.
	s := newSyncedMailTest(t)
	disconnect, err := s.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = disconnect.Rollback(context.Background()) })
	_, err = disconnect.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", s.account)
	require.NoError(t, err)

	// When the member asks to sync it meanwhile, and the disconnect
	// commits.
	called := false
	requested := postgrestest.Blocked(t, s.conn, func() error {
		_, err := s.db.RequestSync(t.Context(), memberid.From(s.member), s.account, func(mailsync.SyncRequest) (time.Time, error) {
			called = true
			return microtime.Now(), nil
		})
		return err
	}, "the request waits for the disconnect")
	require.NoError(t, disconnect.Commit(t.Context()))

	// Then the request is not found, and records nothing.
	require.ErrorIs(t, postgrestest.Receive(t, requested), mailsync.ErrNotFound)
	assert.False(t, called)
	assert.Zero(t, savedJobs(t, s.conn, "amplop.sync"))
}

// Another member's account, or one gone, is not found, before request is
// called.
func TestRequestSyncNotFound(t *testing.T) {
	s := newSyncedMailTest(t)
	stranger := insertConnectingMember(t, s.conn, "stranger@example.com")

	called := false
	request := func(mailsync.SyncRequest) (time.Time, error) {
		called = true
		return microtime.Now(), nil
	}
	_, strangerErr := s.db.RequestSync(t.Context(), memberid.From(stranger), s.account, request)
	_, goneErr := s.db.RequestSync(t.Context(), memberid.From(s.member), s.other+100, request)

	require.ErrorIs(t, strangerErr, mailsync.ErrNotFound)
	require.ErrorIs(t, goneErr, mailsync.ErrNotFound)
	assert.False(t, called)
}
