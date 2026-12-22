package mailstore

import (
	"slices"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/label"
	"amplop/internal/mail/mailsync"
	"amplop/internal/util/memberid"
)

// nestedMailboxes are [threadMailboxes] with 2026 under Receipts.
var nestedMailboxes = append(slices.Clone(threadMailboxes),
	mailsync.Mailbox{ProviderID: "Label_2", Name: "2026", ProviderParentID: "Label_1", MadeBy: mailsync.MadeByMember})

// A saved mailbox is a label when [mailsync.Mailbox.IsLabel] says so: only
// when it has no role and the member made it.
func TestMailboxIsLabel(t *testing.T) {
	// Given a mailbox for each pairing of a role or none and its maker. Gmail
	// has none with a role that the member made; an IMAP server, whose
	// folders are all the member's, does.
	s := newSyncedMailTest(t)
	mailboxes := []mailsync.Mailbox{
		{ProviderID: "role, provider's", Name: "a", Role: mailsync.RoleSent, MadeBy: mailsync.MadeByProvider},
		{ProviderID: "role, member's", Name: "b", Role: mailsync.RoleSent, MadeBy: mailsync.MadeByMember},
		{ProviderID: "no role, provider's", Name: "c", MadeBy: mailsync.MadeByProvider},
		{ProviderID: "no role, member's", Name: "d", MadeBy: mailsync.MadeByMember},
	}

	// When they are saved.
	s.update(t, s.account, mailsync.Change{State: running(1), Mailboxes: mailboxes})

	// Then the database and the method agree on each, and one is a label.
	for _, mailbox := range mailboxes {
		var saved bool
		require.NoError(t, s.conn.QueryRow(t.Context(),
			"SELECT is_label FROM mailboxes WHERE connected_account_id = $1 AND provider_mailbox_id = $2",
			s.account, mailbox.ProviderID).Scan(&saved))
		want := mailbox.ProviderID == "no role, member's"
		assert.Equal(t, want, saved, "saved: %s", mailbox.ProviderID)
		assert.Equal(t, want, mailbox.IsLabel(), "IsLabel: %s", mailbox.ProviderID)
	}
}

// An account's labels are listed each with its parent, or with none when
// that is no label; an account of another member is not found.
func TestListLabels(t *testing.T) {
	c := newConversationReadTest(t)
	c.update(t, c.account, mailsync.Change{State: running(1), Mailboxes: append(slices.Clone(nestedMailboxes),
		mailsync.Mailbox{ProviderID: "Label_3", Name: "Odd", ProviderParentID: "INBOX", MadeBy: mailsync.MadeByMember})})
	receipts := c.mailboxID(t, c.account, "Label_1")

	labels, err := c.db.ListLabels(t.Context(), memberid.From(c.member), c.account)

	require.NoError(t, err)
	assert.Equal(t, []label.Label{
		{ID: c.mailboxID(t, c.account, "Label_2"), AccountID: c.account, ProviderID: "Label_2", Name: "2026", Parent: receipts},
		{ID: c.mailboxID(t, c.account, "Label_3"), AccountID: c.account, ProviderID: "Label_3", Name: "Odd"},
		{ID: receipts, AccountID: c.account, ProviderID: "Label_1", Name: "Receipts"},
	}, labels)

	_, err = c.db.ListLabels(t.Context(), memberid.From(c.member), c.strangerAccount)
	require.ErrorIs(t, err, connectedaccount.ErrNotFound)
}

// An account with no labels lists none, and is found.
func TestListLabelsNone(t *testing.T) {
	c := newSyncedMailTest(t)

	labels, err := c.db.ListLabels(t.Context(), memberid.From(c.member), c.account)

	require.NoError(t, err)
	assert.Empty(t, labels)
}

// A label's account is found only for the member's own label.
func TestReadLabelAccount(t *testing.T) {
	c := newConversationReadTest(t)

	accountID, err := c.db.ReadLabelAccount(t.Context(), memberid.From(c.member), c.mailboxID(t, c.account, "Label_1"))
	require.NoError(t, err)
	assert.Equal(t, c.account, accountID)

	for name, id := range map[string]uuid.UUID{
		"another member's": c.mailboxID(t, c.strangerAccount, "Label_1"),
		"the inbox":        c.mailboxID(t, c.account, "INBOX"),
		"no such label":    uuid.New(),
	} {
		_, err := c.db.ReadLabelAccount(t.Context(), memberid.From(c.member), id)
		assert.ErrorIs(t, err, label.ErrNotFound, name)
	}
}
