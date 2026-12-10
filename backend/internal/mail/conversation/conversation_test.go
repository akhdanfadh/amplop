package conversation

import (
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/mailsync"
)

func TestParsePlace(t *testing.T) {
	for _, view := range Views {
		place, err := ParsePlace(string(view))
		require.NoError(t, err)

		assert.Equal(t, Place{View: view}, place)
		assert.Equal(t, string(view), place.String())
	}
}

func TestParsePlaceMailbox(t *testing.T) {
	label := uuid.New()

	place, err := ParsePlace(label.String())

	require.NoError(t, err)
	assert.Equal(t, Place{Mailbox: label}, place)
	assert.Equal(t, label.String(), place.String())
}

func TestParsePlaceInvalid(t *testing.T) {
	for _, text := range []string{"", "Inbox", "drafts", "label", uuid.Nil().String()} {
		_, err := ParsePlace(text)

		require.ErrorIs(t, err, ErrInvalidPlace, text)
	}
}

// A conversation is in each place its list shows it in: Starred only
// when it is in All mail too.
func TestConversationIn(t *testing.T) {
	clients, family := uuid.New(), uuid.New()
	c := Conversation{InInbox: true, InSpam: true, InAllMail: true, Flagged: true, LabelIDs: []uuid.UUID{clients}}
	spamOnly := Conversation{InSpam: true, Flagged: true}

	in := map[Place]bool{}
	for _, place := range []Place{{View: ViewInbox}, {View: ViewStarred}, {View: ViewSent}, {View: ViewAll}, {View: ViewSpam}, {View: ViewTrash}, {Mailbox: clients}, {Mailbox: family}} {
		in[place] = c.In(place)
	}

	assert.Equal(t, map[Place]bool{
		{View: ViewInbox}: true, {View: ViewStarred}: true, {View: ViewSent}: false, {View: ViewAll}: true,
		{View: ViewSpam}: true, {View: ViewTrash}: false, {Mailbox: clients}: true, {Mailbox: family}: false,
	}, in)
	assert.False(t, spamOnly.In(Place{View: ViewStarred}))
	assert.True(t, spamOnly.In(Place{View: ViewSpam}))
}

func TestMessagePlaces(t *testing.T) {
	gmails := Mailbox{ID: uuid.New(), MadeBy: mailsync.MadeByProvider}
	labelled := message(1, "asha", inbox, receipts, gmails)
	trashed := message(2, "blair", trash)
	junk := message(3, "casey", spam)
	reply := message(4, "member", sent)

	assert.Equal(t, []uuid.UUID{receipts.ID}, labelled.LabelIDs(), "only the member's own mailboxes with no role")
	assert.Equal(t, []uuid.UUID{}, trashed.LabelIDs())
	assert.Equal(t, []bool{false, false}, []bool{labelled.InSpam(), labelled.InTrash()})
	assert.Equal(t, []bool{false, true}, []bool{trashed.InSpam(), trashed.InTrash()})
	assert.Equal(t, []bool{true, false}, []bool{junk.InSpam(), junk.InTrash()})
	assert.False(t, labelled.InSent())
	assert.True(t, reply.InSent(), "its account sent it")
}
