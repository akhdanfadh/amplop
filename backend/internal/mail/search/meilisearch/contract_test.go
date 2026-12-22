package meilisearch

import (
	"context"
	"math"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
)

// Members in the contract's documents.
var asha, budi = memberid.From(1), memberid.From(2)

// Accounts of the members in the contract's documents.
const (
	ashaWork    int64 = 11
	ashaHome    int64 = 12
	budiAccount int64 = 21
)

// Mailboxes of Asha's work account, by amplop's IDs.
var (
	inboxBox   = uuid.MustParse("019a0000-0000-7000-8000-0000000000a1")
	spamBox    = uuid.MustParse("019a0000-0000-7000-8000-0000000000a2")
	trashBox   = uuid.MustParse("019a0000-0000-7000-8000-0000000000a3")
	clientsBox = uuid.MustParse("019a0000-0000-7000-8000-0000000000a4")
)

// firstPage is the page [query] asks for, larger than what its searches
// find.
var firstPage = search.Query{Page: 1, PageSize: 20}

// The index keeps the contract [search.Index] documents: members kept apart,
// each filter and scope, one message per conversation, the order with no
// words, where a search matched, writes and deletes that may repeat, the
// listing of owners, paging, cancellation, and what it refuses before it
// runs. Meilisearch's own matching of text, and a document that reached the
// wrong index, have tests of their own.
func TestContract(t *testing.T) {
	t.Run("accounts", func(t *testing.T) {
		index := newIndex(t)
		work := messageIn(asha, ashaWork, "invoice")
		home := messageIn(asha, ashaHome, "invoice")
		upsert(t, index, work, home, messageIn(budi, budiAccount, "invoice"))

		// Budi's account ID asks for Budi's mail, which Asha never gets,
		// alone or beside Asha's own.
		q := query("invoice")
		q.Accounts = []int64{budiAccount}
		named := searched(t, index, asha, q)
		q.Accounts = []int64{ashaWork, ashaHome, budiAccount}
		mixed := find(t, index, asha, q)

		assert.Empty(t, named.Hits)
		assert.Zero(t, named.Total)
		assert.ElementsMatch(t, []uuid.UUID{work.ID, home.ID}, mixed.IDs)
		assert.Equal(t, 2, mixed.Total)
	})

	t.Run("large IDs", func(t *testing.T) {
		// Two IDs a 64-bit float, which JSON numbers often become, cannot
		// tell apart: 2^53 and 2^53 + 1.
		const first, second int64 = 1 << 53, 1<<53 + 1
		member, other := memberid.From(first), memberid.From(second)
		mine := messageIn(member, first, "invoice")
		theirs := messageIn(other, second, "invoice")
		index := newIndex(t)
		upsert(t, index, mine, theirs)

		found := find(t, index, member, query("invoice"))
		require.NoError(t, index.DeleteAccount(t.Context(), other, second))
		kept := find(t, index, member, query("invoice"))

		assert.Equal(t, foundIDs{IDs: []uuid.UUID{mine.ID}, Total: 1}, found)
		assert.Equal(t, foundIDs{IDs: []uuid.UUID{mine.ID}, Total: 1}, kept)
	})

	t.Run("scope excludes mailboxes", func(t *testing.T) {
		index := newIndex(t)
		inbox := messageIn(asha, ashaWork, "invoice")
		inbox.MailboxIDs = []uuid.UUID{inboxBox, clientsBox}
		// In the inbox and Spam at once: one excluded mailbox leaves it out.
		spam := messageIn(asha, ashaWork, "invoice")
		spam.MailboxIDs = []uuid.UUID{inboxBox, spamBox}
		trash := messageIn(asha, ashaWork, "invoice")
		trash.MailboxIDs = []uuid.UUID{trashBox}
		// In no mailbox, e.g. archived in Gmail.
		none := messageIn(asha, ashaWork, "invoice")
		upsert(t, index, inbox, spam, trash, none)

		q := query("invoice")
		q.Scopes = excluding(spamBox, trashBox)
		result := find(t, index, asha, q)

		assert.ElementsMatch(t, []uuid.UUID{inbox.ID, none.ID}, result.IDs)
	})

	t.Run("scope by conversation", func(t *testing.T) {
		index := newIndex(t)
		// The message is in no mailbox itself; its conversation is in
		// Clients and the inbox, e.g. through a reply.
		clients := messageIn(asha, ashaWork, "invoice")
		clients.ConversationMailboxIDs = []uuid.UUID{clientsBox, inboxBox}
		inbox := messageIn(asha, ashaWork, "invoice")
		inbox.ConversationMailboxIDs = []uuid.UUID{inboxBox}
		upsert(t, index, clients, inbox, messageIn(asha, ashaWork, "invoice"))

		q := query("invoice")
		q.Scopes = []search.Scope{{InConversation: []uuid.UUID{clientsBox, spamBox}}}
		result := find(t, index, asha, q)

		assert.Equal(t, []uuid.UUID{clients.ID}, result.IDs)
	})

	t.Run("scope flagged", func(t *testing.T) {
		index := newIndex(t)
		starred := messageIn(asha, ashaWork, "invoice")
		starred.ConversationFlagged = true
		upsert(t, index, starred, messageIn(asha, ashaWork, "invoice"))

		q := query("invoice")
		q.Scopes = []search.Scope{{Flagged: true}}
		result := find(t, index, asha, q)

		assert.Equal(t, []uuid.UUID{starred.ID}, result.IDs)
	})

	t.Run("scope holds every part", func(t *testing.T) {
		index := newIndex(t)
		kept := messageIn(asha, ashaWork, "invoice")
		kept.ConversationMailboxIDs = []uuid.UUID{clientsBox}
		kept.ConversationFlagged = true
		// Its conversation is in Clients and starred, but it is in Trash.
		trashed := messageIn(asha, ashaWork, "invoice")
		trashed.ConversationMailboxIDs = []uuid.UUID{clientsBox}
		trashed.ConversationFlagged = true
		trashed.MailboxIDs = []uuid.UUID{trashBox}
		unstarred := messageIn(asha, ashaWork, "invoice")
		unstarred.ConversationMailboxIDs = []uuid.UUID{clientsBox}
		upsert(t, index, kept, trashed, unstarred)

		q := query("invoice")
		q.Scopes = []search.Scope{{InConversation: []uuid.UUID{clientsBox}, Flagged: true, Exclude: []uuid.UUID{trashBox}}}
		result := find(t, index, asha, q)

		assert.Equal(t, []uuid.UUID{kept.ID}, result.IDs)
	})

	t.Run("any of the scopes", func(t *testing.T) {
		index := newIndex(t)
		clients := messageIn(asha, ashaWork, "invoice")
		clients.ConversationMailboxIDs = []uuid.UUID{clientsBox}
		spam := messageIn(asha, ashaWork, "invoice")
		spam.ConversationMailboxIDs = []uuid.UUID{spamBox}
		spam.MailboxIDs = []uuid.UUID{spamBox}
		// In Clients too, but in Spam, which the Clients scope leaves out
		// and the Spam scope does not reach.
		both := messageIn(asha, ashaWork, "invoice")
		both.ConversationMailboxIDs = []uuid.UUID{clientsBox}
		both.MailboxIDs = []uuid.UUID{spamBox}
		upsert(t, index, clients, spam, both, messageIn(asha, ashaWork, "invoice"))

		q := query("invoice")
		q.Scopes = []search.Scope{
			{InConversation: []uuid.UUID{clientsBox}, Exclude: []uuid.UUID{spamBox}},
			{InConversation: []uuid.UUID{spamBox}},
		}
		result := find(t, index, asha, q)

		assert.ElementsMatch(t, []uuid.UUID{clients.ID, spam.ID}, result.IDs)
		assert.Equal(t, 2, result.Total)
	})

	t.Run("from", func(t *testing.T) {
		index := newIndex(t)
		fajar := messageIn(asha, ashaWork, "invoice")
		// Two senders, one written in capitals.
		both := messageIn(asha, ashaWork, "invoice")
		both.FromAddresses = []string{"ani@example.com", "Citra@Example.com"}
		umlaut := messageIn(asha, ashaWork, "invoice")
		umlaut.FromAddresses = []string{"Ümit@example.com"}
		theirs := messageIn(budi, budiAccount, "invoice")
		theirs.FromAddresses = []string{"citra@example.com"}
		upsert(t, index, fajar, both, umlaut, theirs)

		sentBy := func(from ...string) []uuid.UUID {
			q := query("invoice")
			q.From = from
			return find(t, index, asha, q).IDs
		}

		assert.Equal(t, []uuid.UUID{both.ID}, sentBy("CITRA@example.com"), "any sender, ignoring case")
		assert.ElementsMatch(t, []uuid.UUID{fajar.ID, both.ID}, sentBy("nobody@example.com", "fajar@example.com", "ani@example.com"), "any of them")
		assert.Equal(t, []uuid.UUID{umlaut.ID}, sentBy("ümit@example.com"), "beyond ASCII")
		assert.Empty(t, sentBy("citra@example"), "the whole address")
	})

	t.Run("dates", func(t *testing.T) {
		index := newIndex(t)
		at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
		// Milliseconds apart, as Gmail dates messages.
		first := messageIn(asha, ashaWork, "invoice")
		first.InternalDate = at
		second := messageIn(asha, ashaWork, "invoice")
		second.InternalDate = at.Add(900 * time.Millisecond)
		third := messageIn(asha, ashaWork, "invoice")
		third.InternalDate = at.Add(time.Second)
		upsert(t, index, first, second, third)

		within := func(since, before time.Time) []uuid.UUID {
			q := query("invoice")
			q.Since, q.Before = since, before
			return find(t, index, asha, q).IDs
		}
		ms := time.Millisecond

		assert.ElementsMatch(t, []uuid.UUID{second.ID, third.ID}, within(at.Add(500*ms), time.Time{}), "since")
		assert.ElementsMatch(t, []uuid.UUID{first.ID, second.ID}, within(time.Time{}, at.Add(time.Second)), "before, not at")
		assert.ElementsMatch(t, []uuid.UUID{first.ID}, within(time.Time{}, at.Add(500*ms)), "before, within a second")
		assert.Equal(t, []uuid.UUID{second.ID}, within(at.Add(100*ms), at.Add(950*ms)), "between")
		// A bound finer than a millisecond keeps a message exactly as a
		// bound at that instant does.
		assert.Equal(t, []uuid.UUID{second.ID}, within(at.Add(900*ms-1), at.Add(900*ms+1)), "finer than a millisecond")
		assert.Equal(t, []uuid.UUID{first.ID}, within(at, at.Add(1)), "at since")
	})

	t.Run("bad range", func(t *testing.T) {
		index := newIndex(t)
		at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)

		equal, swapped := query("invoice"), query("invoice")
		equal.Since, equal.Before = at, at
		swapped.Since, swapped.Before = at.Add(time.Hour), at
		_, equalErr := index.Search(t.Context(), asha, equal)
		_, swappedErr := index.Search(t.Context(), asha, swapped)

		require.ErrorIs(t, equalErr, search.ErrBadRange)
		require.ErrorIs(t, swappedErr, search.ErrBadRange)
	})

	t.Run("attachment", func(t *testing.T) {
		index := newIndex(t)
		with := messageIn(asha, ashaWork, "invoice")
		with.HasAttachment = true
		without := messageIn(asha, ashaWork, "invoice")
		upsert(t, index, with, without)

		q := query("invoice")
		q.WithAttachment = true
		result := find(t, index, asha, q)

		assert.Equal(t, foundIDs{IDs: []uuid.UUID{with.ID}, Total: 1}, result)
	})

	t.Run("filters before one per conversation", func(t *testing.T) {
		index := newIndex(t)
		// The attachment came first; a newer reply has none.
		attached := messageIn(asha, ashaWork, "invoice")
		attached.HasAttachment = true
		reply := messageIn(asha, ashaWork, "invoice")
		reply.ThreadID = attached.ThreadID
		reply.InternalDate = attached.InternalDate.Add(time.Hour)
		// The words in one message, the attachment in another.
		words := messageIn(asha, ashaWork, "invoice")
		file := messageIn(asha, ashaWork, "scan")
		file.ThreadID = words.ThreadID
		file.HasAttachment = true
		upsert(t, index, attached, reply, words, file)

		q := query("invoice")
		q.WithAttachment = true
		result := find(t, index, asha, q)

		assert.Equal(t, foundIDs{IDs: []uuid.UUID{attached.ID}, Total: 1}, result)
	})

	t.Run("newest first with no words", func(t *testing.T) {
		index := newIndex(t)
		at := time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC)
		// Written in another order than their dates.
		middle := messageIn(asha, ashaWork, "hello")
		middle.InternalDate = at
		oldest := messageIn(asha, ashaWork, "invoice")
		oldest.InternalDate = at.Add(-time.Hour)
		newest := messageIn(asha, ashaHome, "receipt")
		newest.InternalDate = at.Add(time.Hour)
		// Newer than the rest, but filtered out.
		other := messageIn(asha, ashaWork, "hello")
		other.InternalDate = at.Add(2 * time.Hour)
		other.FromAddresses = []string{"citra@example.com"}
		upsert(t, index, middle, oldest, newest, other)

		q := search.Query{From: []string{"fajar@example.com"}, Page: 1, PageSize: 2}
		first := find(t, index, asha, q)
		q.Page = 2
		second := find(t, index, asha, q)
		all := searched(t, index, asha, search.Query{Page: 1, PageSize: 20})

		assert.Equal(t, foundIDs{IDs: []uuid.UUID{newest.ID, middle.ID}, Total: 3}, first)
		assert.Equal(t, foundIDs{IDs: []uuid.UUID{oldest.ID}, Total: 3}, second)
		for _, hit := range all.Hits {
			assert.Empty(t, hit.SubjectMatches)
			assert.Empty(t, hit.ExcerptMatches)
		}
	})

	t.Run("cancelled", func(t *testing.T) {
		index := newIndex(t)
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		added := messageIn(asha, ashaWork, "invoice")

		_, searchErr := index.Search(ctx, asha, query("invoice"))
		_, ownersErr := index.Owners(ctx)
		_, idsErr := index.DocumentIDs(ctx, asha)
		errs := map[string]error{
			"prepare":        index.Prepare(ctx),
			"upsert":         index.Upsert(ctx, []search.Document{added}),
			"delete":         index.Delete(ctx, asha, []uuid.UUID{added.ID}),
			"delete account": index.DeleteAccount(ctx, asha, ashaWork),
			"search":         searchErr,
			"owners":         ownersErr,
			"document IDs":   idsErr,
			"delete owner":   index.DeleteOwner(ctx, asha),
		}
		result := find(t, index, asha, query("invoice"))

		for name, err := range errs {
			require.ErrorIs(t, err, context.Canceled, name)
		}
		assert.Empty(t, result.IDs)
	})

	t.Run("fields", func(t *testing.T) {
		index := newIndex(t)
		subject := messageIn(asha, ashaWork, "invoice")
		from := messageIn(asha, ashaWork, "hello")
		from.From = "Citra <citra@example.com>"
		to := messageIn(asha, ashaWork, "hello")
		to.To = []string{"Dewi <dewi@example.com>"}
		cc := messageIn(asha, ashaWork, "hello")
		cc.CC = []string{"Eka <eka@example.com>"}
		body := messageIn(asha, ashaWork, "hello")
		body.BodyText = "the quarterly report"
		alt := messageIn(asha, ashaWork, "hello")
		alt.AltText = "the annual budget"
		upsert(t, index, subject, from, to, cc, body, alt)

		cases := map[string]uuid.UUID{"invoice": subject.ID, "citra": from.ID, "dewi": to.ID, "eka": cc.ID, "quarterly": body.ID, "annual": alt.ID}
		for word, want := range cases {
			result := find(t, index, asha, query(word))
			assert.Equal(t, []uuid.UUID{want}, result.IDs, word)
		}
	})

	t.Run("one per conversation", func(t *testing.T) {
		index := newIndex(t)
		// The newer of two equal matches is the conversation's best, though
		// written second.
		older := messageIn(asha, ashaWork, "invoice")
		newer := messageIn(asha, ashaWork, "invoice")
		newer.ThreadID = older.ThreadID
		newer.InternalDate = older.InternalDate.Add(time.Hour)
		// The same thread ID in another account is another conversation.
		home := messageIn(asha, ashaHome, "invoice")
		home.ThreadID = older.ThreadID
		upsert(t, index, older, newer, home)

		result := find(t, index, asha, query("invoice"))

		assert.ElementsMatch(t, []uuid.UUID{newer.ID, home.ID}, result.IDs)
		assert.Equal(t, 2, result.Total)
	})

	t.Run("conversation without its excluded messages", func(t *testing.T) {
		index := newIndex(t)
		trashed := messageIn(asha, ashaWork, "invoice")
		trashed.MailboxIDs = []uuid.UUID{trashBox}
		kept := messageIn(asha, ashaWork, "invoice")
		kept.ThreadID = trashed.ThreadID
		kept.InternalDate = trashed.InternalDate.Add(-time.Hour)
		upsert(t, index, trashed, kept)

		q := query("invoice")
		q.Scopes = excluding(trashBox)
		result := find(t, index, asha, q)

		assert.Equal(t, foundIDs{IDs: []uuid.UUID{kept.ID}, Total: 1}, result)
	})

	t.Run("matches", func(t *testing.T) {
		index := newIndex(t)
		// Bytes, not characters, before the match: é and the dash take more
		// than one each.
		both := messageIn(asha, ashaWork, "Café — invoice")
		both.BodyText = "Please pay the invoice today."
		subject := messageIn(asha, ashaWork, "Paid invoice")
		subject.BodyText = "Thank you."
		upsert(t, index, both, subject)

		result := searched(t, index, asha, query("invoice"))
		byID := map[uuid.UUID]search.Hit{}
		for _, hit := range result.Hits {
			byID[hit.ID] = hit
		}
		inBoth, inSubject := byID[both.ID], byID[subject.ID]

		assert.Equal(t, both.Subject, inBoth.Subject)
		assert.Equal(t, []search.Span{{Start: len("Café — "), Length: len("invoice")}}, inBoth.SubjectMatches)
		require.Len(t, inBoth.ExcerptMatches, 1)
		match := inBoth.ExcerptMatches[0]
		assert.Equal(t, "invoice", inBoth.Excerpt[match.Start:match.Start+match.Length])
		assert.Contains(t, inBoth.Excerpt, "pay the invoice today")
		assert.Equal(t, []search.Span{{Start: len("Paid "), Length: len("invoice")}}, inSubject.SubjectMatches)
		assert.Empty(t, inSubject.Excerpt)
		assert.Empty(t, inSubject.ExcerptMatches)
	})

	t.Run("empty text", func(t *testing.T) {
		index := newIndex(t)
		first := messageIn(asha, ashaWork, "invoice")
		second := messageIn(asha, ashaWork, "hello")
		upsert(t, index, first, second, messageIn(budi, budiAccount, "invoice"))

		result := find(t, index, asha, query(""))

		assert.ElementsMatch(t, []uuid.UUID{first.ID, second.ID}, result.IDs)
	})

	t.Run("delete", func(t *testing.T) {
		index := newIndex(t)
		kept := messageIn(asha, ashaWork, "invoice")
		first := messageIn(asha, ashaWork, "invoice")
		second := messageIn(asha, ashaWork, "invoice")
		upsert(t, index, kept, first, second)

		// One ID the index never had.
		ids := []uuid.UUID{first.ID, second.ID, uuid.New()}
		require.NoError(t, index.Delete(t.Context(), asha, ids))
		require.NoError(t, index.Delete(t.Context(), asha, ids))
		result := find(t, index, asha, query("invoice"))

		assert.Equal(t, []uuid.UUID{kept.ID}, result.IDs)
	})

	t.Run("delete account", func(t *testing.T) {
		index := newIndex(t)
		work := messageIn(asha, ashaWork, "invoice")
		home := messageIn(asha, ashaHome, "invoice")
		upsert(t, index, work, home)

		require.NoError(t, index.DeleteAccount(t.Context(), asha, ashaWork))
		require.NoError(t, index.DeleteAccount(t.Context(), asha, ashaWork))
		result := find(t, index, asha, query("invoice"))

		assert.Equal(t, []uuid.UUID{home.ID}, result.IDs)
	})

	t.Run("one ID, two owners", func(t *testing.T) {
		index := newIndex(t)
		mine := messageIn(asha, ashaWork, "invoice")
		theirs := mine
		theirs.OwnerUserID = budi
		theirs.ConnectedAccountID = budiAccount
		upsert(t, index, mine)
		upsert(t, index, theirs)

		require.NoError(t, index.Delete(t.Context(), budi, []uuid.UUID{theirs.ID}))
		kept := find(t, index, asha, query("invoice"))
		gone := find(t, index, budi, query("invoice"))

		assert.Equal(t, []uuid.UUID{mine.ID}, kept.IDs)
		assert.Empty(t, gone.IDs)
	})

	t.Run("deletes stay with the owner", func(t *testing.T) {
		index := newIndex(t)
		theirs := messageIn(budi, budiAccount, "invoice")
		upsert(t, index, messageIn(asha, ashaWork, "invoice"), theirs)

		// Asha names Budi's message and Budi's account.
		require.NoError(t, index.Delete(t.Context(), asha, []uuid.UUID{theirs.ID}))
		require.NoError(t, index.DeleteAccount(t.Context(), asha, budiAccount))
		result := find(t, index, budi, query("invoice"))

		assert.Equal(t, []uuid.UUID{theirs.ID}, result.IDs)
	})

	t.Run("nothing indexed yet", func(t *testing.T) {
		index := newIndex(t)
		upsert(t, index, messageIn(asha, ashaWork, "invoice"))

		// Budi has never had a document indexed.
		result := find(t, index, budi, query("invoice"))
		deleted := index.Delete(t.Context(), budi, []uuid.UUID{uuid.New()})
		deletedAccount := index.DeleteAccount(t.Context(), budi, budiAccount)
		listed, err := index.DocumentIDs(t.Context(), budi)
		require.NoError(t, err)

		assert.Empty(t, result.IDs)
		assert.Equal(t, 0, result.Total)
		require.NoError(t, deleted)
		require.NoError(t, deletedAccount)
		assert.Empty(t, listed)
	})

	t.Run("pages", func(t *testing.T) {
		index := newIndex(t)
		all := []search.Document{
			messageIn(asha, ashaWork, "invoice"),
			messageIn(asha, ashaWork, "invoice"),
			messageIn(asha, ashaWork, "invoice"),
		}
		upsert(t, index, all...)

		q := search.Query{Text: "invoice", Page: 1, PageSize: 2}
		first := find(t, index, asha, q)
		q.Page = 2
		second := find(t, index, asha, q)
		q.Page = 3
		past := find(t, index, asha, q)
		q.Page = math.MaxInt
		far := find(t, index, asha, q)
		// (Page - 1) * PageSize overflows a 64-bit offset.
		overflow := find(t, index, asha, search.Query{Text: "invoice", Page: 1<<62 + 1, PageSize: 4})
		huge := find(t, index, asha, search.Query{Text: "invoice", Page: math.MaxInt, PageSize: math.MaxInt})
		whole := find(t, index, asha, search.Query{Text: "invoice", Page: 1, PageSize: math.MaxInt})

		assert.Len(t, first.IDs, 2)
		assert.Len(t, second.IDs, 1)
		assert.ElementsMatch(t, []uuid.UUID{all[0].ID, all[1].ID, all[2].ID}, append(first.IDs, second.IDs...))
		assert.Empty(t, past.IDs)
		assert.Empty(t, far.IDs)
		assert.Empty(t, overflow.IDs)
		assert.Empty(t, huge.IDs)
		assert.Len(t, whole.IDs, 3)
		totals := []int{first.Total, second.Total, past.Total, far.Total, overflow.Total, huge.Total, whole.Total}
		assert.Equal(t, []int{3, 3, 3, 3, 3, 3, 3}, totals)
	})

	t.Run("most counted", func(t *testing.T) {
		index := newIndex(t)
		all := make([]search.Document, search.MaxTotal+3)
		for n := range all {
			all[n] = messageIn(asha, ashaWork, "invoice")
		}
		upsert(t, index, all...)

		result := find(t, index, asha, search.Query{Text: "invoice", Page: 1, PageSize: 10})

		assert.Len(t, result.IDs, 10)
		assert.Equal(t, search.MaxTotal, result.Total)
	})

	t.Run("refused", func(t *testing.T) {
		index := newIndex(t)
		ids := []uuid.UUID{uuid.New()}

		_, noOwner := index.Search(t.Context(), memberid.ID{}, query("invoice"))
		_, noPage := index.Search(t.Context(), asha, search.Query{Text: "invoice", PageSize: 20})
		_, noSize := index.Search(t.Context(), asha, search.Query{Text: "invoice", Page: 1})
		noDeleteOwner := index.Delete(t.Context(), memberid.ID{}, ids)
		noAccountOwner := index.DeleteAccount(t.Context(), memberid.ID{}, ashaWork)
		_, noListOwner := index.DocumentIDs(t.Context(), memberid.ID{})
		noRemovedOwner := index.DeleteOwner(t.Context(), memberid.ID{})
		unowned := messageIn(memberid.ID{}, ashaWork, "invoice")
		noUpsertOwner := index.Upsert(t.Context(), []search.Document{messageIn(asha, ashaWork, "invoice"), unowned})
		stored := find(t, index, asha, query("invoice"))

		require.ErrorIs(t, noOwner, search.ErrNoOwner)
		require.ErrorIs(t, noPage, search.ErrBadPage)
		require.ErrorIs(t, noSize, search.ErrBadPage)
		require.ErrorIs(t, noDeleteOwner, search.ErrNoOwner)
		require.ErrorIs(t, noAccountOwner, search.ErrNoOwner)
		require.ErrorIs(t, noListOwner, search.ErrNoOwner)
		require.ErrorIs(t, noRemovedOwner, search.ErrNoOwner)
		// A batch with one unowned document writes none of it.
		require.ErrorIs(t, noUpsertOwner, search.ErrNoOwner)
		assert.Empty(t, stored.IDs)
	})

	t.Run("nothing to write", func(t *testing.T) {
		index := newIndex(t)

		require.NoError(t, index.Upsert(t.Context(), nil))
		require.NoError(t, index.Delete(t.Context(), asha, nil))
	})

	t.Run("owners", func(t *testing.T) {
		index := newIndex(t)
		mine := messageIn(asha, ashaWork, "invoice")
		theirs := messageIn(budi, budiAccount, "invoice")
		upsert(t, index, mine, theirs)

		// An owner whose documents were all deleted is still kept.
		require.NoError(t, index.Delete(t.Context(), asha, []uuid.UUID{mine.ID}))
		kept, err := index.Owners(t.Context())
		require.NoError(t, err)
		require.NoError(t, index.DeleteOwner(t.Context(), asha))
		require.NoError(t, index.DeleteOwner(t.Context(), asha))
		left, err := index.Owners(t.Context())
		require.NoError(t, err)

		assert.ElementsMatch(t, []memberid.ID{asha, budi}, kept)
		assert.Equal(t, []memberid.ID{budi}, left)
	})

	t.Run("delete owner", func(t *testing.T) {
		index := newIndex(t)
		mine := messageIn(asha, ashaWork, "invoice")
		theirs := messageIn(budi, budiAccount, "invoice")
		upsert(t, index, mine, theirs)

		require.NoError(t, index.DeleteOwner(t.Context(), asha))
		gone := find(t, index, asha, query("invoice"))
		kept := find(t, index, budi, query("invoice"))
		// Written again after the delete, the owner is back.
		upsert(t, index, mine)
		back := find(t, index, asha, query("invoice"))

		assert.Empty(t, gone.IDs)
		assert.Equal(t, []uuid.UUID{theirs.ID}, kept.IDs)
		assert.Equal(t, []uuid.UUID{mine.ID}, back.IDs)
	})
}

// messageIn returns a message of owner's in account with subject, a new ID,
// and a thread of its own, received at a fixed time.
func messageIn(owner memberid.ID, account int64, subject string) search.Document {
	id := uuid.New()
	return search.Document{
		ID:                 id,
		OwnerUserID:        owner,
		ConnectedAccountID: account,
		ThreadID:           "thread-" + id.String(),
		InternalDate:       time.Date(2026, 11, 7, 9, 0, 0, 0, time.UTC),
		Subject:            subject,
		From:               "Fajar <fajar@example.com>",
		FromAddresses:      []string{"fajar@example.com"},
	}
}

// excluding returns one scope that leaves out messages in any of ids.
func excluding(ids ...uuid.UUID) []search.Scope {
	return []search.Scope{{Exclude: ids}}
}

// query returns a search for text on the first page.
func query(text string) search.Query {
	q := firstPage
	q.Text = text
	return q
}

// upsert adds documents to index, failing the test on an error.
func upsert(t *testing.T, index *Index, documents ...search.Document) {
	t.Helper()
	require.NoError(t, index.Upsert(t.Context(), documents))
}

// foundIDs is the IDs and total of a search's result.
type foundIDs struct {
	IDs   []uuid.UUID
	Total int
}

// find searches index as owner, failing the test on an error, and returns
// the IDs it found.
func find(t *testing.T, index *Index, owner memberid.ID, q search.Query) foundIDs {
	t.Helper()
	result := searched(t, index, owner, q)
	out := foundIDs{IDs: []uuid.UUID{}, Total: result.Total}
	for _, hit := range result.Hits {
		out.IDs = append(out.IDs, hit.ID)
	}
	return out
}

// searched searches index as owner, failing the test on an error.
func searched(t *testing.T, index *Index, owner memberid.ID, q search.Query) search.Result {
	t.Helper()
	result, err := index.Search(t.Context(), owner, q)
	require.NoError(t, err)
	return result
}
