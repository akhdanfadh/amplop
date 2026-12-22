package search

import (
	"strings"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/conversation"
	"amplop/internal/mail/mailsync"
)

// Each place becomes the scope that finds what its list shows: by the
// conversation's mailboxes or star, and through no message in Spam, Trash,
// or drafts, or for Spam and Trash in drafts alone.
func TestScopes(t *testing.T) {
	// Given a member with two mailboxes for the inbox's role, one in each
	// account, none for Sent, and a label.
	inbox := []uuid.UUID{uuid.New(), uuid.New()}
	junk, trash, drafts := []uuid.UUID{uuid.New()}, []uuid.UUID{uuid.New()}, []uuid.UUID{uuid.New()}
	label := uuid.New()
	roles := map[mailsync.Role][]uuid.UUID{
		mailsync.RoleInbox: inbox, mailsync.RoleJunk: junk, mailsync.RoleTrash: trash, mailsync.RoleDrafts: drafts,
	}
	hidden := []uuid.UUID{junk[0], trash[0], drafts[0]}

	for _, c := range []struct {
		name   string
		places []conversation.Place
		want   []Scope
	}{
		{"all mail is everywhere but the hidden mailboxes", []conversation.Place{{View: conversation.ViewAll}}, []Scope{{Exclude: hidden}}},
		{"starred goes by the star", []conversation.Place{{View: conversation.ViewStarred}}, []Scope{{Flagged: true, Exclude: hidden}}},
		{"inbox goes by its mailboxes", []conversation.Place{{View: conversation.ViewInbox}}, []Scope{{InConversation: inbox, Exclude: hidden}}},
		{"spam shows its own messages", []conversation.Place{{View: conversation.ViewSpam}}, []Scope{{InConversation: junk, Exclude: drafts}}},
		{"trash shows its own messages", []conversation.Place{{View: conversation.ViewTrash}}, []Scope{{InConversation: trash, Exclude: drafts}}},
		{"a label goes by its mailbox", []conversation.Place{{Mailbox: label}}, []Scope{{InConversation: []uuid.UUID{label}, Exclude: hidden}}},
		{"a view with no mailbox is left out", []conversation.Place{{View: conversation.ViewSent}}, nil},
		{
			"all mail, spam and trash are searched together",
			[]conversation.Place{{View: conversation.ViewAll}, {View: conversation.ViewSpam}, {View: conversation.ViewTrash}},
			[]Scope{{Exclude: hidden}, {InConversation: junk, Exclude: drafts}, {InConversation: trash, Exclude: drafts}},
		},
		{
			"several keep their order",
			[]conversation.Place{{Mailbox: label}, {View: conversation.ViewSent}, {View: conversation.ViewSpam}},
			[]Scope{{InConversation: []uuid.UUID{label}, Exclude: hidden}, {InConversation: junk, Exclude: drafts}},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When the places become scopes.
			got := scopes(c.places, roles)

			// Then each is the one its list goes by.
			assert.Equal(t, c.want, got)
		})
	}

	t.Run("sent goes by its mailboxes", func(t *testing.T) {
		sent := []uuid.UUID{uuid.New()}

		got := scopes([]conversation.Place{{View: conversation.ViewSent}}, map[mailsync.Role][]uuid.UUID{mailsync.RoleSent: sent})

		assert.Equal(t, []Scope{{InConversation: sent}}, got)
	})
}

// Storage shows a found message in a place while its conversation is there
// and the message itself is not hidden: a draft never shows, and a message
// in Spam or Trash only in those two.
func TestShown(t *testing.T) {
	label := uuid.New()
	all, inbox := conversation.Place{View: conversation.ViewAll}, conversation.Place{View: conversation.ViewInbox}
	spam, trash := conversation.Place{View: conversation.ViewSpam}, conversation.Place{View: conversation.ViewTrash}
	inInbox := conversation.Conversation{InInbox: true, InAllMail: true}

	for _, c := range []struct {
		name         string
		roles        []mailsync.Role
		conversation conversation.Conversation
		places       []conversation.Place
		want         bool
	}{
		{"in the place", []mailsync.Role{mailsync.RoleInbox}, inInbox, []conversation.Place{inbox}, true},
		{"archived itself, its conversation in the place", nil, inInbox, []conversation.Place{inbox}, true},
		{"in the second of the places", nil, conversation.Conversation{InAllMail: true, LabelIDs: []uuid.UUID{label}}, []conversation.Place{inbox, {Mailbox: label}}, true},
		{"moved out of the place since", nil, conversation.Conversation{InAllMail: true}, []conversation.Place{inbox, {Mailbox: label}}, false},
		{"a draft", []mailsync.Role{mailsync.RoleInbox, mailsync.RoleDrafts}, inInbox, []conversation.Place{all, inbox}, false},
		{"a draft in trash", []mailsync.Role{mailsync.RoleTrash, mailsync.RoleDrafts}, conversation.Conversation{InTrash: true}, []conversation.Place{trash}, false},
		{"spam, in Spam", []mailsync.Role{mailsync.RoleJunk}, conversation.Conversation{InSpam: true}, []conversation.Place{spam}, true},
		{"trashed, in Trash", []mailsync.Role{mailsync.RoleTrash}, conversation.Conversation{InInbox: true, InAllMail: true, InTrash: true}, []conversation.Place{trash}, true},
		{"trashed, its conversation in the inbox", []mailsync.Role{mailsync.RoleTrash}, conversation.Conversation{InInbox: true, InAllMail: true, InTrash: true}, []conversation.Place{inbox, all}, false},
		{"spam, its conversation in the inbox", []mailsync.Role{mailsync.RoleJunk}, conversation.Conversation{InInbox: true, InAllMail: true, InSpam: true}, []conversation.Place{inbox, all}, false},
	} {
		t.Run(c.name, func(t *testing.T) {
			// When storage is asked whether the places show the message.
			got := shown(Stored{Roles: c.roles, Conversation: c.conversation}, c.places)

			// Then it goes by where the message and its conversation are now.
			assert.Equal(t, c.want, got)
		})
	}
}

// A page keeps the index's order and total, and shows what storage holds:
// without a message deleted, or whose conversation left the places, since
// the index saw it.
func TestPageOf(t *testing.T) {
	// Given four messages the index found, and storage's rows for three of
	// them in another order, one since archived.
	inbox := []conversation.Place{{View: conversation.ViewInbox}}
	stored := func(subject string, inInbox bool) Stored {
		return Stored{
			Message:      Message{ID: uuid.New(), Subject: subject},
			Conversation: conversation.Conversation{ID: uuid.New(), InInbox: inInbox, InAllMail: true},
		}
	}
	first, second, archived := stored("First", true), stored("Second", true), stored("Archived", false)
	result := Result{Total: 7, Hits: []Hit{{ID: first.Message.ID}, {ID: uuid.New()}, {ID: archived.Message.ID}, {ID: second.Message.ID}}}

	// When they become a page.
	page := pageOf(result, []Stored{second, archived, first}, inbox)

	// Then the two still there are shown as the index ordered them, and the
	// total is the index's.
	assert.Equal(t, Page{Total: 7, Found: []Found{
		{Conversation: first.Conversation, Message: first.Message},
		{Conversation: second.Conversation, Message: second.Message},
	}}, page)
}

// A result shows the message as storage holds it, and marks only words the
// query matched in the text it shows.
func TestPageOfMatches(t *testing.T) {
	const snippet = "The provider's excerpt"
	subject := []Span{{Start: 0, Length: len("Invoice")}}

	for _, c := range []struct {
		name string
		hit  Hit
		want Found // Message and Conversation left out
	}{
		{
			"the subject and the body matched",
			Hit{Subject: "Invoice", SubjectMatches: subject, Excerpt: "The invoice is paid.", ExcerptMatches: []Span{{Start: 4, Length: 7}}},
			Found{SubjectMatches: subject, Preview: "The invoice is paid.", PreviewMatches: []Span{{Start: 4, Length: 7}}},
		},
		{
			"the subject changed since: nothing in it is marked",
			Hit{Subject: "Invoice, old", SubjectMatches: subject},
			Found{Preview: snippet},
		},
		{
			"the body did not match: the provider's preview, unmarked",
			Hit{Subject: "Invoice", SubjectMatches: subject},
			Found{SubjectMatches: subject, Preview: snippet},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given storage's message.
			m := Stored{Message: Message{ID: uuid.New(), Subject: "Invoice", Preview: snippet}, Conversation: conversation.Conversation{InAllMail: true}}
			c.hit.ID = m.Message.ID

			// When the index's hit becomes a result.
			page := pageOf(Result{Hits: []Hit{c.hit}, Total: 1}, []Stored{m}, []conversation.Place{{View: conversation.ViewAll}})

			// Then it marks what it shows.
			c.want.Message, c.want.Conversation = m.Message, m.Conversation
			assert.Equal(t, []Found{c.want}, page.Found)
		})
	}
}

// An excerpt keeps at most three words before its first match, so the match
// shows on a narrow screen, and its matches move with the text.
func TestLead(t *testing.T) {
	for _, c := range []struct{ name, excerpt, want string }{
		{"fewer words before it", "one two invoice three", "one two invoice three"},
		{"three words before it", "one two three invoice", "one two three invoice"},
		{"more are cut", "one two three four five invoice six", "…three four five invoice six"},
		{"any space parts words", "one two\n\nthree  four\tfive invoice", "…three  four\tfive invoice"},
		{"characters of several bytes", "zéro un deux trois quatre invoice", "…deux trois quatre invoice"},
		{"cut already by the index", "…two three four five invoice", "…three four five invoice"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a match on one word, and one on its first letters.
			at := strings.Index(c.excerpt, "invoice")

			// When the excerpt is cut.
			got, matches := lead(c.excerpt, []Span{{Start: at, Length: len("invoice")}, {Start: at + 2, Length: 3}})

			// Then the same words are marked in it.
			assert.Equal(t, c.want, got)
			moved := strings.Index(got, "invoice")
			assert.Equal(t, []Span{{Start: moved, Length: len("invoice")}, {Start: moved + 2, Length: 3}}, matches)
		})
	}
}

// Spans that leave the text, are empty, or start or end inside a
// character are dropped; the rest are kept in order.
func TestWithin(t *testing.T) {
	text := "é invoice" // é takes two bytes

	got := within(text, []Span{
		{Start: 0, Length: 2},  // é
		{Start: 1, Length: 2},  // starts inside é
		{Start: 0, Length: 1},  // ends inside é
		{Start: 3, Length: 7},  // invoice
		{Start: 3, Length: 8},  // past the end
		{Start: -1, Length: 2}, // before the start
		{Start: 3, Length: 0},  // empty
	})

	assert.Equal(t, []Span{{Start: 0, Length: 2}, {Start: 3, Length: 7}}, got)
}

// Spans come back sorted, overlapping ones merged into one, and adjacent
// ones kept apart.
func TestWithinMerges(t *testing.T) {
	text := "東京都 and more"

	got := within(text, []Span{
		{Start: 13, Length: 4}, // more, out of order
		{Start: 0, Length: 9},  // 東京都
		{Start: 3, Length: 6},  // 京都, inside the one before
		{Start: 9, Length: 1},  // the space, right after it
	})
	partly := within(text, []Span{{Start: 0, Length: 6}, {Start: 3, Length: 6}}) // 東京 and 京都

	assert.Equal(t, []Span{{Start: 0, Length: 9}, {Start: 9, Length: 1}, {Start: 13, Length: 4}}, got)
	assert.Equal(t, []Span{{Start: 0, Length: 9}}, partly)
}
