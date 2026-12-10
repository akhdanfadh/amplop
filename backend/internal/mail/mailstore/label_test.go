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

// An account's labels are its mailboxes with no role that the member
// made, each with its parent; an account of another member is not found.
func TestListLabels(t *testing.T) {
	c := newConversationReadTest(t)
	c.update(t, c.account, mailsync.Change{State: running(1), Mailboxes: nestedMailboxes})
	receipts := c.mailboxID(t, c.account, "Label_1")

	labels, err := c.db.ListLabels(t.Context(), memberid.From(c.member), c.account)

	require.NoError(t, err)
	assert.Equal(t, []label.Label{
		{ID: c.mailboxID(t, c.account, "Label_2"), AccountID: c.account, ProviderID: "Label_2", Name: "2026", Parent: receipts},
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
