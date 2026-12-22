package search

import (
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/util/memberid"
)

// A message's document holds its headers as a reader sees them, the
// addresses alone of its senders, its own and its conversation's places, and
// the text a view shows apart from the text it does not.
func TestDocumentOf(t *testing.T) {
	// Given a message with two senders, and its stored text.
	source := Source{
		ID:           uuid.New(),
		AccountID:    11,
		ThreadID:     "thread-1",
		InternalDate: time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC),
		Subject:      "Invoice",
		From:         []mailsync.Address{{Name: "Citra", Address: "citra@example.com"}, {Address: "Eka@Example.com"}},
		To:           []mailsync.Address{{Address: "asha@example.com"}, {Name: "Dewi", Address: "dewi@example.com"}},
		CC:           []mailsync.Address{{Name: "Farah", Address: "farah@example.com"}},
		MailboxIDs:   []uuid.UUID{uuid.New()},

		ConversationMailboxIDs: []uuid.UUID{uuid.New(), uuid.New()},
		ConversationFlagged:    true,
		HasParts:               true,
	}
	texts := messagecontent.MessageTexts{
		Shown: []messagecontent.StoredText{
			{MediaType: "text/html", Content: []byte("<p>Please <b>pay</b></p>")},
			{MediaType: "text/plain", Content: []byte("Thanks")},
		},
		// A calendar's text is no format the index reads.
		Hidden: []messagecontent.StoredText{
			{MediaType: "text/calendar", Content: []byte("BEGIN:VCALENDAR")},
			{MediaType: "text/plain", Content: []byte("Pay, please")},
		},
		HasAttachment: true,
	}
	want := Document{
		ID:                 source.ID,
		OwnerUserID:        memberid.From(1),
		ConnectedAccountID: 11,
		ThreadID:           "thread-1",
		InternalDate:       source.InternalDate,
		Subject:            "Invoice",
		From:               "Citra <citra@example.com>, Eka@Example.com",
		To:                 []string{"asha@example.com", "Dewi <dewi@example.com>"},
		CC:                 []string{"Farah <farah@example.com>"},
		FromAddresses:      []string{"citra@example.com", "Eka@Example.com"},
		MailboxIDs:         source.MailboxIDs,

		ConversationMailboxIDs: source.ConversationMailboxIDs,
		ConversationFlagged:    true,
	}
	withText := want
	withText.BodyText, withText.AltText, withText.HasAttachment = "Please pay Thanks", "Pay, please", true

	for _, c := range []struct {
		name  string
		texts messagecontent.MessageTexts
		want  Document
	}{
		{"with its body stored", texts, withText},
		{"by its headers alone until then", messagecontent.MessageTexts{}, want},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When it becomes a document.
			got := documentOf(memberid.From(1), source, c.texts)

			// Then the document holds all of it.
			assert.Equal(t, c.want, got)
		})
	}
}

// An entry of From with no address, e.g. a group's name, gives no sender to
// filter on.
func TestDocumentOfGroup(t *testing.T) {
	// Given a message from a group and one address.
	source := Source{From: []mailsync.Address{{Name: "Undisclosed"}, {Address: "citra@example.com"}}}

	// When it becomes a document.
	got := documentOf(memberid.From(1), source, messagecontent.MessageTexts{})

	// Then only the address can be filtered on.
	assert.Equal(t, []string{"citra@example.com"}, got.FromAddresses)
}
