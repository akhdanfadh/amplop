package outgoingmessage

import (
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// testAnswered is a message in account 5's thread t-1 that answered
// another.
func testAnswered() Answered {
	return Answered{
		ConnectedAccountID: 5,
		ProviderThreadID:   "t-1",
		Subject:            "Lunch on Friday?",
		InternetMessageID:  "<c@example.com>",
		InReplyTo:          []string{"<b@example.com>"},
		References:         []string{"<a@example.com>", "<b@example.com>"},
	}
}

// A reply's threading follows RFC 5322 section 3.6.4, counting a msg-id
// that cannot be written again as missing.
func TestReplyThreading(t *testing.T) {
	// Too long by one octet (RFC 5536 section 3.1.3).
	tooLong := "<" + strings.Repeat("x", 240) + "@example.co>"
	many := make([]string, 60)
	for i := range many {
		many[i] = "<" + strconv.Itoa(i) + "@example.com>"
	}

	tests := []struct {
		name           string
		change         func(*Answered)
		wantInReplyTo  string
		wantReferences []string
	}{
		{
			name:           "no references, one parent",
			change:         func(a *Answered) { a.References = nil },
			wantInReplyTo:  "<c@example.com>",
			wantReferences: []string{"<b@example.com>", "<c@example.com>"},
		},
		{
			name: "no references, two parents",
			change: func(a *Answered) {
				a.References = nil
				a.InReplyTo = []string{"<a@example.com>", "<b@example.com>"}
			},
			wantInReplyTo:  "<c@example.com>",
			wantReferences: []string{"<c@example.com>"},
		},
		{
			name: "no parents",
			change: func(a *Answered) {
				a.References = nil
				a.InReplyTo = nil
			},
			wantInReplyTo:  "<c@example.com>",
			wantReferences: []string{"<c@example.com>"},
		},
		{
			name:           "no message id",
			change:         func(a *Answered) { a.InternetMessageID = "" },
			wantReferences: []string{"<a@example.com>", "<b@example.com>"},
		},
		{
			name:           "message id too long",
			change:         func(a *Answered) { a.InternetMessageID = tooLong },
			wantReferences: []string{"<a@example.com>", "<b@example.com>"},
		},
		{
			name: "no headers",
			change: func(a *Answered) {
				a.InternetMessageID = ""
				a.References = nil
				a.InReplyTo = nil
			},
			wantReferences: []string{},
		},
		{
			name:           "reference not writable",
			change:         func(a *Answered) { a.References = []string{"<a@example.com>", "<b b@example.com>", tooLong} },
			wantInReplyTo:  "<c@example.com>",
			wantReferences: []string{"<a@example.com>", "<c@example.com>"},
		},
		{
			name: "only parent not writable",
			change: func(a *Answered) {
				a.References = nil
				a.InReplyTo = []string{tooLong}
			},
			wantInReplyTo:  "<c@example.com>",
			wantReferences: []string{"<c@example.com>"},
		},
		{
			name:           "obsolete references",
			change:         func(a *Answered) { a.References = []string{"<a@example.com>", "<local-only>", `<"q"@example.com>`} },
			wantInReplyTo:  "<c@example.com>",
			wantReferences: []string{"<a@example.com>", "<c@example.com>"},
		},
		{
			name:           "obsolete message id",
			change:         func(a *Answered) { a.InternetMessageID = "<local-only>" },
			wantReferences: []string{"<a@example.com>", "<b@example.com>"},
		},
		{
			name: "one of two parents writable",
			change: func(a *Answered) {
				a.References = nil
				a.InReplyTo = []string{"<b@example.com>", tooLong}
			},
			wantInReplyTo:  "<c@example.com>",
			wantReferences: []string{"<c@example.com>"},
		},
		{
			name:           "long thread",
			change:         func(a *Answered) { a.References = many },
			wantInReplyTo:  "<c@example.com>",
			wantReferences: append(append([]string{many[0]}, many[len(many)-48:]...), "<c@example.com>"),
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			answered := testAnswered()
			tc.change(&answered)

			threading := replyThreading(answered)

			assert.Equal(t, tc.wantInReplyTo, threading.InReplyTo)
			assert.Equal(t, tc.wantReferences, threading.References)
		})
	}
}

// A reply's subject keeps the answered message's base subject, which
// subject threading compares (RFC 5256 section 2.1), adding one "Re: "
// (RFC 5322 section 3.6.5) when it fits within 500 characters.
func TestReplySubject(t *testing.T) {
	tests := []struct {
		name, subject, want string
	}{
		{name: "plain", subject: "Lunch", want: "Re: Lunch"},
		{name: "already a reply", subject: "Re: Lunch", want: "Re: Lunch"},
		{name: "already a reply, upper case", subject: "RE: Lunch", want: "RE: Lunch"},
		{name: "already a reply, no space", subject: "re:Lunch", want: "re:Lunch"},
		{name: "word starting re", subject: "Rebooking", want: "Re: Rebooking"},
		{name: "forward", subject: "Fwd: Lunch", want: "Re: Fwd: Lunch"},
		{name: "localized prefix", subject: "AW: Lunch", want: "Re: AW: Lunch"},
		{name: "empty", subject: "", want: "Re: "},
		{name: "short", subject: "R", want: "Re: R"},
		{name: "non-ASCII", subject: "Caf\u00e9", want: "Re: Caf\u00e9"},
		// Base subjects treat tabs and line breaks as spaces.
		{name: "white space controls", subject: "Lunch\r\n on\tFriday", want: "Re: Lunch   on Friday"},
		{name: "other control character", subject: "Lunch\x01", want: "Re: Lunch "},
		{name: "prefix fits", subject: strings.Repeat("\u00e9", 496), want: "Re: " + strings.Repeat("\u00e9", 496)},
		{name: "prefix does not fit", subject: strings.Repeat("\u00e9", 497), want: strings.Repeat("\u00e9", 497)},
		{name: "longest kept", subject: strings.Repeat("\u00e9", 500), want: strings.Repeat("\u00e9", 500)},
		{name: "too long", subject: strings.Repeat("\u00e9", 600), want: strings.Repeat("\u00e9", 500)},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, replySubject(tc.subject))
		})
	}
}

// A reply takes the answered message's subject and threading, and its
// Gmail thread only when sent from the account that holds it: a thread ID
// belongs to one mailbox.
func TestReplyTo(t *testing.T) {
	answered := testAnswered()
	next := NewMessage{From: "me@gmail.com", Content: testContent(), AmplopMessageID: "<d@gmail.com>", Threading: Threading{References: []string{}}}
	threading := Threading{InReplyTo: "<c@example.com>", References: []string{"<a@example.com>", "<b@example.com>", "<c@example.com>"}}

	fromHolder := replyTo(next, Sender{ConnectedAccountID: answered.ConnectedAccountID}, answered)
	fromOther := replyTo(next, Sender{ConnectedAccountID: answered.ConnectedAccountID + 1}, answered)

	for name, reply := range map[string]NewMessage{"from the holder": fromHolder, "from another account": fromOther} {
		assert.Equal(t, "Re: Lunch on Friday?", reply.Subject, name)
		assert.Equal(t, threading, reply.Threading, name)
		assert.Equal(t, next.Body, reply.Body, name)
	}
	assert.Equal(t, "t-1", fromHolder.ProviderThreadID)
	assert.Empty(t, fromOther.ProviderThreadID)
}
