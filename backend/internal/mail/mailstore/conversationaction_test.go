package mailstore

import (
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/conversation"
	"amplop/internal/util/memberid"
)

// [DB.ListThreads] finds the member's conversations' threads, each with
// its newest message not in Sent, in any of their accounts, and leaves out
// another member's and an unknown ID.
func TestListThreads(t *testing.T) {
	c := newConversationReadTest(t)
	c.saveTo(t, c.account, threadMessage("a1", "t1", 1, "asha", "INBOX"), threadMessage("a2", "t1", 2, "member", "SENT"))
	c.saveTo(t, c.other, threadMessage("b1", "t2", 1, "blair", "INBOX"))
	c.saveTo(t, c.strangerAccount, threadMessage("s1", "t3", 1, "casey", "INBOX"))
	mine := c.conversations(t, c.account)["t1"].ID
	other := c.conversations(t, c.other)["t2"].ID
	strangers := c.conversations(t, c.strangerAccount)["t3"].ID

	threads, err := c.db.ListThreads(t.Context(), memberid.From(c.member), []uuid.UUID{mine, other, strangers, uuid.New()})

	require.NoError(t, err)
	assert.ElementsMatch(t, []conversation.Thread{
		{ID: mine, AccountID: c.account, ProviderThreadID: "t1", ProviderNewestMessageID: "a1"},
		{ID: other, AccountID: c.other, ProviderThreadID: "t2", ProviderNewestMessageID: "b1"},
	}, threads)
}

// [DB.ReadConversations] returns the member's rows in the order asked,
// leaving out another member's and an unknown ID.
func TestReadConversations(t *testing.T) {
	c := newConversationReadTest(t)
	c.saveTo(t, c.account, threadMessage("a1", "t1", 1, "asha", "INBOX"), threadMessage("a2", "t2", 2, "asha", "INBOX"))
	c.saveTo(t, c.strangerAccount, threadMessage("s1", "t3", 1, "casey", "INBOX"))
	first := c.conversations(t, c.account)["t1"].ID
	second := c.conversations(t, c.account)["t2"].ID
	strangers := c.conversations(t, c.strangerAccount)["t3"].ID

	rows, err := c.db.ReadConversations(t.Context(), memberid.From(c.member), []uuid.UUID{second, strangers, uuid.New(), first})

	require.NoError(t, err)
	require.Len(t, rows, 2)
	assert.Equal(t, second, rows[0].ID)
	assert.Equal(t, first, rows[1].ID)
	assert.True(t, rows[1].InInbox)
}
