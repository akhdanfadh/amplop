package apitests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/mail/search"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/server/servertest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// searchPath is Search Conversations' path under api's address.
const searchPath = "/api/v0/conversations/search"

// searchRebuild is the schedule that indexes every member's mail again.
const searchRebuild = "amplop.search-rebuild.nightly"

// found returns the subjects of member's conversations that a search
// through api finds for query, e.g. "q=invoice".
func found(t testing.TB, api *servertest.Copy, member *http.Client, query string) []string {
	t.Helper()
	return searchFor(t, api, member, "place=all&"+query).subjects()
}

// textMatch is where a search matched a text, in UTF-16 code units.
type textMatch struct{ Start, Length int }

// searchPage is what a test reads of a page of a search's results.
type searchPage struct {
	Results []struct {
		Conversation json.RawMessage
		Match        struct {
			MessageID      uuid.UUID `json:"messageId"`
			Date           time.Time
			From           []struct{ Name, Address string }
			Subject        string
			SubjectMatches []textMatch `json:"subjectMatches"`
			Preview        string
			PreviewMatches []textMatch `json:"previewMatches"`
		}
	}
	Total int
}

// subjects returns the subject of the message each result matched through,
// in the page's order.
func (p searchPage) subjects() []string {
	subjects := []string{}
	for _, result := range p.Results {
		subjects = append(subjects, result.Match.Subject)
	}
	return subjects
}

// searchFor returns what member finds through api for query, e.g.
// "place=inbox&q=invoice".
func searchFor(t testing.TB, api *servertest.Copy, member *http.Client, query string) searchPage {
	t.Helper()
	var page struct{ Data searchPage }
	getJSON(t, member, api.URL.JoinPath(searchPath).String()+"?"+query, http.StatusOK, &page)
	return page.Data
}

// searchIndex returns the search index api uses, for a test to read what
// was stored in it, or to make it differ from storage.
func searchIndex(api *servertest.Copy) *meilisearch.Index {
	return meilisearch.New(meilisearch.Settings{URL: api.Config.Search.URL, Key: api.Config.Search.Key, IndexPrefix: api.Config.Search.IndexPrefix})
}

// A search finds a member's conversations by their messages, and shows
// each as its list does. The subtests share one deployment, whose mail
// none changes.
func TestSearchConversations(t *testing.T) {
	t.Parallel()

	// Given a member with two accounts. In alex's, one conversation or more
	// in each place, a newer one before an older one in this order; blair's
	// holds one, the newest.
	const alex, blair = "alex@example.com", "blair@example.com"
	newest := microtime.Now().Add(-time.Hour).Truncate(time.Second)
	hours := func(n int) time.Time { return newest.Add(-time.Duration(n) * time.Hour) }
	const snippet = "The provider's excerpt"
	seed := googleemulator.Seed{
		Users:  []googleemulator.User{{Email: alex, Name: "Alex"}, {Email: blair, Name: "Blair"}},
		Labels: []googleemulator.Label{{ID: "Label_1", Mailbox: alex, Name: "Clients"}},
		Messages: []googleemulator.Message{
			{
				ID: "m1", ThreadID: "t1", Mailbox: alex, From: "Citra <citra@example.net>", To: "Alex <alex@example.com>", Cc: "Dewi <dewi@example.org>",
				Subject: "Café 😀 invoice", Snippet: snippet, Body: "Hello there Alex, please pay the invoice today.",
				LabelIDs: []string{"INBOX", "UNREAD"}, Received: hours(1),
			},
			{
				ID: "m2", ThreadID: "t2", Mailbox: alex, From: "Farah <farah@example.net>", Subject: "Starred invoice", Snippet: snippet, Body: "Thank you.",
				LabelIDs: []string{"STARRED", "Label_1"}, Received: hours(2),
			},
			{
				ID: "m3", ThreadID: "t3", Mailbox: alex, From: "Alex <alex@example.com>", To: "Gilang <gilang@example.net>",
				Subject: "Sent invoice", Snippet: snippet, LabelIDs: []string{"SENT"}, Received: hours(3),
			},
			{ID: "m4", ThreadID: "t4", Mailbox: alex, From: "farah@example.net", Subject: "Spam invoice", Snippet: snippet, LabelIDs: []string{"SPAM"}, Received: hours(4)},
			{ID: "m5", ThreadID: "t5", Mailbox: alex, From: "farah@example.net", Subject: "Trash invoice", Snippet: snippet, LabelIDs: []string{"TRASH"}, Received: hours(5)},
			{ID: "m6", ThreadID: "t6", Mailbox: blair, From: "farah@example.net", Subject: "Blair's invoice", Snippet: snippet, Received: hours(0)},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", blair))
	deployment.WaitForJobs(t)
	fire(t, deployment, messageBodiesSchedule)
	deployment.WaitForJobs(t)
	const cafe, starred, sent, spam, trash, blairs = "Café 😀 invoice", "Starred invoice", "Sent invoice", "Spam invoice", "Trash invoice", "Blair's invoice"
	clients := labelPlace(t, api, member, "Clients")

	t.Run("a result", func(t *testing.T) {
		var listed struct {
			Data struct{ Conversations []json.RawMessage }
		}
		getJSON(t, member, api.URL.JoinPath("/api/v0/conversations").String()+"?place=inbox&account="+strconv.FormatInt(account, 10), http.StatusOK, &listed)
		require.Len(t, listed.Data.Conversations, 1)

		page := searchFor(t, api, member, "place=inbox&q=today+invoice")

		// The conversation as its list shows it, and its message, whose
		// matches count an emoji as the two units JavaScript does.
		require.Len(t, page.Results, 1)
		assert.Equal(t, 1, page.Total)
		result := page.Results[0]
		assert.JSONEq(t, string(listed.Data.Conversations[0]), string(result.Conversation))
		match := result.Match
		assert.Equal(t, messageIDs(t, deployment, account)["m1"], match.MessageID.String())
		assert.True(t, hours(1).Equal(match.Date), "date %v", match.Date)
		require.Len(t, match.From, 1)
		assert.Equal(t, "Citra", match.From[0].Name)
		assert.Equal(t, "citra@example.net", match.From[0].Address)
		assert.Equal(t, cafe, match.Subject)
		assert.Equal(t, []textMatch{{Start: 8, Length: len("invoice")}}, match.SubjectMatches)
		assert.Equal(t, "…please pay the invoice today.", match.Preview)
		assert.Equal(t, []textMatch{{Start: 16, Length: len("invoice")}, {Start: 24, Length: len("today")}}, match.PreviewMatches)
	})

	t.Run("a body without the words", func(t *testing.T) {
		page := searchFor(t, api, member, "q=starred")

		// The provider's excerpt, with nothing marked.
		require.Len(t, page.Results, 1)
		assert.Equal(t, snippet, page.Results[0].Match.Preview)
		assert.Equal(t, []textMatch{}, page.Results[0].Match.PreviewMatches)
	})

	since, before := hours(2), hours(1)
	jakarta := time.FixedZone("", 7*60*60)
	at := func(instant time.Time) string { return url.QueryEscape(instant.In(jakarta).Format(time.RFC3339Nano)) }
	for _, c := range []struct {
		name, query string
		want        []string
	}{
		{"no words finds all mail", "", []string{blairs, cafe, starred, sent}},
		{"empty parameters are none", "q=&since=&before=&has=", []string{blairs, cafe, starred, sent}},
		{"no place is all mail", "q=invoice", []string{blairs, cafe, starred, sent}},
		{"all", "place=all&q=invoice", []string{blairs, cafe, starred, sent}},
		{"inbox", "place=inbox&q=invoice", []string{blairs, cafe}},
		{"starred", "place=starred&q=invoice", []string{starred}},
		{"sent", "place=sent&q=invoice", []string{sent}},
		{"spam", "place=spam&q=invoice", []string{spam}},
		{"trash", "place=trash&q=invoice", []string{trash}},
		{"a label", "place=" + clients + "&q=invoice", []string{starred}},
		{"any of several places", "place=" + clients + "&place=trash&q=invoice", []string{starred, trash}},
		{"one account", "account=" + strconv.FormatInt(account, 10) + "&q=invoice", []string{cafe, starred, sent}},
		{"a sender's name", "q=citra", []string{cafe}},
		{"a recipient", "q=gilang", []string{sent}},
		{"a copied recipient", "q=dewi", []string{cafe}},
		{"any of several senders, ignoring case", "from=CITRA%40example.net&from=farah%40example.net", []string{blairs, cafe, starred}},
		{"since is inclusive", "since=" + at(since), []string{blairs, cafe, starred}},
		{"before is exclusive", "before=" + at(before), []string{starred, sent}},
		{"since and before", "since=" + at(since) + "&before=" + at(before), []string{starred}},
		{"bounds within a second", "since=" + at(since.Add(500*time.Millisecond)) + "&before=" + at(before.Add(500*time.Millisecond)), []string{cafe}},
	} {
		t.Run(c.name, func(t *testing.T) {
			page := searchFor(t, api, member, c.query)

			assert.ElementsMatch(t, c.want, page.subjects())
			assert.Equal(t, len(c.want), page.Total)
		})
	}

	t.Run("newest first without words, a page at a time", func(t *testing.T) {
		whole := searchFor(t, api, member, "")
		second := searchFor(t, api, member, "page=2&limit=3")

		// The second page goes on after the first three, with one total.
		assert.Equal(t, []string{blairs, cafe, starred, sent}, whole.subjects())
		assert.Equal(t, []string{sent}, second.subjects())
		assert.Equal(t, 4, second.Total)
	})

	// The administrator connected nothing, so no mailbox has the role of
	// Spam or Sent. The index holds a message of theirs all the same, e.g.
	// one a disconnect has yet to remove, which such a place does not count.
	t.Run("a view with no mailbox", func(t *testing.T) {
		admin := deployment.Admin(t)
		adminID := memberid.From(memberID(t, deployment, servertest.AdminEmail))
		require.NoError(t, searchIndex(api).Upsert(t.Context(), adminID, []search.Document{{ID: uuid.New(), Subject: "Invoice"}}))
		require.Equal(t, 1, searchFor(t, api, admin, "q=invoice").Total)

		page := searchFor(t, api, admin, "place=spam&place=sent&q=invoice")

		assert.Empty(t, page.Results)
		assert.Zero(t, page.Total)
	})
}

// A search's input that is out of its limits is refused where it stands,
// and one of an account or a label the member does not have is not found.
func TestSearchRefused(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	var inbox uuid.UUID
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT id FROM mailboxes WHERE role = 'inbox'").Scan(&inbox))
	// An address of 254 characters, the most a sender may have.
	longAddress := "a@" + strings.Repeat("b", 248) + ".com"
	const placeMessage, addressMessage = "Choose a view or one of your labels.", "Enter an email address, like name@example.com."
	refuse := func(t *testing.T, query string) (int, []byte) {
		t.Helper()
		return sendJSON(t, member, http.MethodGet, api.URL.JoinPath(searchPath).String()+"?"+query, "")
	}

	for _, c := range []struct{ name, query, location, message string }{
		{"blank words", "q=%20%20", "query.q", "Enter a valid value."},
		{"201 characters", "q=" + strings.Repeat("a", 201), "query.q", "Use at most 200 characters."},
		{"page 0", "page=0", "query.page", "Enter a whole number from 1 to 1000."},
		{"page 1001", "page=1001", "query.page", "Enter a whole number from 1 to 1000."},
		{"a page that is no number", "page=two", "query.page", "Enter a valid value."},
		{"limit 0", "limit=0", "query.limit", "Enter a whole number from 1 to 50."},
		{"limit 51", "limit=51", "query.limit", "Enter a whole number from 1 to 50."},
		{"account 0", "account=0", "query.account", "Enter 1 or more."},
		{"a place that is none", "place=inbox&place=drafts", "query.place[1]", placeMessage},
		{"a place in capitals", "place=Inbox", "query.place[0]", placeMessage},
		{"a label's name", "place=inbox&place=label-name", "query.place[1]", placeMessage},
		// Huma skips a parameter whose first value is empty, checks and all.
		{"an empty first place", "place=&place=inbox", "query.place[0]", placeMessage},
		{"21 places", strings.Repeat("place=inbox&", 21), "query.place", "Use at most 20 items."},
		{"an empty sender", "from=", "query.from[0]", addressMessage},
		{"an empty first sender", "from=&from=a%40example.com&from=%20", "query.from[0]", addressMessage},
		{"an empty first of 11 senders", "from=&" + strings.Repeat("from=a%40example.com&", 11), "query.from[0]", addressMessage},
		{"a blank sender", "from=%20&from=a%40example.com", "query.from[0]", addressMessage},
		{"a blank last sender", "from=a%40example.com&from=%20", "query.from[1]", addressMessage},
		{"a sender that is no address", "from=amazon", "query.from[0]", addressMessage},
		// Huma's check wants the address net/mail reads, which drops the
		// quotes: a limit amplop accepts.
		{"a sender with a quoted local part", "from=%22a%2Cb%22%40example.com", "query.from[0]", addressMessage},
		{"a sender of 255 characters", "from=" + longAddress + "a", "query.from[0]", "Use at most 254 characters."},
		{"11 senders", strings.Repeat("from=a%40example.com&", 11), "query.from", "Use at most 10 items."},
		{"the zero instant since", "since=0001-01-01T00%3A00%3A00Z", "query.since", "Enter a valid value."},
		{"the zero instant before", "before=0001-01-01T00%3A00%3A00Z", "query.before", "Enter a valid value."},
		{"a date", "since=2026-11-01", "query.since", "Enter a valid value."},
		{"no offset", "since=2026-11-01T00%3A00%3A00", "query.since", "Enter a valid value."},
		{"another has", "has=star", "query.has", "Enter a valid value."},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, raw := refuse(t, c.query)

			require.Equal(t, http.StatusUnprocessableEntity, status, string(raw))
			problem, location := problemOf(t, raw)
			assert.Equal(t, "/api/v0/problems/validation-error", problem)
			assert.Equal(t, c.location, location)
			assert.Equal(t, c.message, inputMessageOf(t, raw))
		})
	}

	// Characters count, not bytes: é takes two.
	t.Run("the longest are accepted", func(t *testing.T) {
		query := "q=" + strings.Repeat("%C3%A9", 200) + "&page=1000&limit=50&" +
			strings.Repeat("place=inbox&", 20) + strings.Repeat("from="+longAddress+"&", 10)

		page := searchFor(t, api, member, query)

		assert.Empty(t, page.Results)
	})

	for _, c := range []struct{ name, query, problem string }{
		{"no such account", "account=999999", "connected-account-not-found"},
		{"no such label", "place=inbox&place=" + uuid.New().String(), "label-not-found"},
		{"a view's mailbox as a label", "place=" + inbox.String(), "label-not-found"},
	} {
		t.Run(c.name, func(t *testing.T) {
			status, raw := refuse(t, c.query)

			require.Equal(t, http.StatusNotFound, status, string(raw))
			problem, _ := problemOf(t, raw)
			assert.Equal(t, "/api/v0/problems/"+c.problem, problem)
		})
	}
}

// Neither of two members with mail finds the other's: not by its words,
// nor by the other's account or label.
func TestSearchTwoMembers(t *testing.T) {
	t.Parallel()

	// Given two members, each with an account, a label, and a message that
	// share a word.
	const alex, blair = "alex@example.com", "blair@example.com"
	seed := googleemulator.Seed{
		Users:  []googleemulator.User{{Email: alex, Name: "Alex"}, {Email: blair, Name: "Blair"}},
		Labels: []googleemulator.Label{{ID: "Label_1", Mailbox: alex, Name: "Work"}, {ID: "Label_2", Mailbox: blair, Name: "Home"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "casey@example.com", Subject: "Alex plumword", Snippet: "x", LabelIDs: []string{"INBOX", "Label_1"}},
			{ID: "m2", Mailbox: blair, From: "casey@example.com", Subject: "Blair plumword", Snippet: "x", LabelIDs: []string{"INBOX", "Label_2"}},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, admin := deployment.Member(t), deployment.Admin(t)
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", alex))
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connectedAccountsPath+"/google", blair))
	deployment.WaitForJobs(t)

	for _, c := range []struct {
		name         string
		mine, theirs *http.Client
		subject      string
		own, other   string // each one's label
	}{
		{"the member", member, admin, "Alex plumword", "Work", "Home"},
		{"the administrator", admin, member, "Blair plumword", "Home", "Work"},
	} {
		account := strconv.FormatInt(listAccounts(t, api, c.theirs)[0].ID, 10)
		for _, refused := range []struct{ name, query, problem string }{
			{"by the other's account", "q=plumword&account=" + account, "connected-account-not-found"},
			// After an own label, since every place is checked.
			{"by the other's label", "q=plumword&place=" + labelPlace(t, api, c.mine, c.own) + "&place=" + labelPlace(t, api, c.theirs, c.other), "label-not-found"},
		} {
			t.Run(c.name+" "+refused.name, func(t *testing.T) {
				status, raw := sendJSON(t, c.mine, http.MethodGet, api.URL.JoinPath(searchPath).String()+"?"+refused.query, "")

				require.Equal(t, http.StatusNotFound, status, string(raw))
				problem, _ := problemOf(t, raw)
				assert.Equal(t, "/api/v0/problems/"+refused.problem, problem)
			})
		}
		t.Run(c.name+" by words", func(t *testing.T) {
			page := searchFor(t, api, c.mine, "q=plumword")

			assert.Equal(t, []string{c.subject}, page.subjects())
			assert.Equal(t, 1, page.Total)
		})
	}
}

// Search follows the member's mail: what changed in storage changes in
// the index once its jobs ran, and until then storage decides what is
// shown. The subtests run in order on one account, each from where the
// last left it. The list a search returns comes from storage, so the total
// alone shows what the index holds.
func TestSearchFollowsMail(t *testing.T) {
	t.Parallel()

	// Given four conversations in the inbox, found by one word, the last with
	// a reply found by another.
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users:   []googleemulator.User{{Email: alex, Name: "Alex"}},
		Clients: []googleemulator.Client{mailApp},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Archived plumword", Snippet: "x"},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Deleted plumword", Snippet: "x"},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "Moved plumword", Snippet: "x"},
			{ID: "m4", ThreadID: "t4", Mailbox: alex, From: "blair@example.com", Subject: "Kept plumword", Snippet: "x"},
			{ID: "m5", ThreadID: "t4", Mailbox: alex, From: "blair@example.com", Subject: "Reply quinceword", Snippet: "x", LabelIDs: []string{"INBOX", "STARRED"}},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	worker := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	require.Equal(t, 4, searchFor(t, api, member, "place=inbox&q=plumword").Total)

	t.Run("a member's action", func(t *testing.T) {
		applyAction(t, api, member, "archive", conversationsIn(t, api, member, "inbox")["Archived plumword"].ID)
		deployment.WaitForJobs(t)

		inbox := searchFor(t, api, member, "place=inbox&q=plumword")
		everywhere := searchFor(t, api, member, "q=plumword")

		assert.ElementsMatch(t, []string{"Deleted plumword", "Moved plumword", "Kept plumword"}, inbox.subjects())
		assert.Equal(t, 3, inbox.Total)
		assert.Contains(t, everywhere.subjects(), "Archived plumword")
		assert.Equal(t, 4, everywhere.Total)
	})

	t.Run("a message deleted at Gmail", func(t *testing.T) {
		require.NoError(t, gmailAs(t, deployment, alex).Users.Messages.Delete("me", "m2").Do())
		syncNow(t, deployment)

		page := searchFor(t, api, member, "place=inbox&q=plumword")

		assert.ElementsMatch(t, []string{"Moved plumword", "Kept plumword"}, page.subjects())
		assert.Equal(t, 2, page.Total)
	})

	// One job indexes the whole conversation: it removes the reply, and writes
	// the message still there, whose conversation only the reply starred.
	t.Run("a reply deleted at Gmail", func(t *testing.T) {
		require.Equal(t, 1, searchFor(t, api, member, "q=quinceword").Total)
		require.Equal(t, 1, searchFor(t, api, member, "place=starred&q=plumword").Total)
		require.NoError(t, gmailAs(t, deployment, alex).Users.Messages.Delete("me", "m5").Do())
		syncNow(t, deployment)

		reply := searchFor(t, api, member, "q=quinceword")
		starred := searchFor(t, api, member, "place=starred&q=plumword")
		page := searchFor(t, api, member, "place=inbox&q=plumword")

		assert.Zero(t, reply.Total)
		assert.Zero(t, starred.Total)
		assert.ElementsMatch(t, []string{"Moved plumword", "Kept plumword"}, page.subjects())
		assert.Equal(t, 2, page.Total)
	})

	t.Run("a conversation moved before the index caught up", func(t *testing.T) {
		worker.Stop(t)
		applyAction(t, api, member, "archive", conversationsIn(t, api, member, "inbox")["Moved plumword"].ID)

		page := searchFor(t, api, member, "place=inbox&q=plumword")

		assert.Equal(t, []string{"Kept plumword"}, page.subjects())
		assert.Equal(t, 2, page.Total, "the index has not caught up, so it counts the moved one")
	})

	t.Run("a disconnected account", func(t *testing.T) {
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		disconnect(t, api, member, account)
		deployment.WaitForJobs(t)

		page := searchFor(t, api, member, "q=plumword")

		assert.Empty(t, page.Results)
		assert.Zero(t, page.Total)
	})
}

// The nightly rebuild makes every member's index what storage holds,
// whatever the index held before.
func TestSearchRebuild(t *testing.T) {
	t.Parallel()

	// Given two members with mail and two without, once every job ran.
	const alex, blair = "alex@example.com", "blair@example.com"
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}, {Email: blair, Name: "Blair"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "casey@example.com", Subject: "One plumword", Snippet: "x"},
			{ID: "m2", Mailbox: alex, From: "casey@example.com", Subject: "Two plumword", Snippet: "x"},
			{ID: "m3", Mailbox: blair, From: "casey@example.com", Subject: "Three plumword", Snippet: "x"},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, admin := deployment.Member(t), deployment.Admin(t)
	account := connectGmail(t, deployment, api, member)
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connectedAccountsPath+"/google", blair))
	_, err := deployment.DB.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('nomail@example.com', 'unused', 'member', now()), ('former@example.com', 'unused', 'member', now())")
	require.NoError(t, err)
	deployment.WaitForJobs(t)
	index := searchIndex(api)
	formerID := memberid.From(memberID(t, deployment, "former@example.com"))
	alexID, blairID := memberid.From(memberID(t, deployment, servertest.MemberEmail)), memberid.From(memberID(t, deployment, servertest.AdminEmail))
	ids := messageIDs(t, deployment, account)
	one, two := uuid.MustParse(ids["m1"]), uuid.MustParse(ids["m2"])
	three := uuid.MustParse(messageIDs(t, deployment, listAccounts(t, api, admin)[0].ID)["m3"])

	// And indexes that differ from storage: one member's lacks a message, and
	// holds one of no message and one of the other member's; the other
	// member's is gone; a member without mail has a document left, e.g. of an
	// account whose removal gave up; and an owner who is no member has one.
	require.NoError(t, index.Upsert(t.Context(), alexID, []search.Document{
		{ID: uuid.New(), ConnectedAccountID: account, Subject: "Ghost"},
		{ID: three, ConnectedAccountID: account, Subject: "Three plumword"},
	}))
	require.NoError(t, index.Upsert(t.Context(), formerID, []search.Document{{ID: uuid.New(), Subject: "Former"}}))
	require.NoError(t, index.Upsert(t.Context(), memberid.From(987654), []search.Document{{ID: uuid.New(), Subject: "Stranger"}}))
	require.NoError(t, index.Delete(t.Context(), alexID, []uuid.UUID{two}))
	require.NoError(t, index.DeleteOwner(t.Context(), blairID))

	// When the nightly schedule fires. Its run lasts until every member's has
	// ended, so only the wait for jobs, which allows for a slow queue, waits
	// for it.
	_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), searchRebuild)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	// Then each member's index holds their messages, so the one left without
	// mail is empty, the stranger's is gone, and the member without mail or
	// index got none.
	documents := func(owner memberid.ID) []uuid.UUID {
		listed, err := index.DocumentIDs(t.Context(), owner)
		require.NoError(t, err)
		return listed
	}
	owners, err := index.Owners(t.Context())
	require.NoError(t, err)
	assert.ElementsMatch(t, []memberid.ID{alexID, blairID, formerID}, owners)
	assert.ElementsMatch(t, []uuid.UUID{one, two}, documents(alexID))
	assert.Equal(t, []uuid.UUID{three}, documents(blairID))
	assert.Empty(t, documents(formerID))
}

// A search the index does not answer is a 503 that says when to try again.
func TestSearchUnavailable(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Settings: servicesDown()})

	got := <-sendAway(deployment.Member(t), jsonRequest(t, http.MethodGet, api.URL.JoinPath(searchPath).String()+"?q=invoice", ""))

	require.NoError(t, got.err)
	require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
	problem, _ := problemOf(t, got.body)
	assert.Equal(t, "/api/v0/problems/search-unavailable", problem)
	assert.Equal(t, "15", got.header.Get("Retry-After"))
}

// A search whose read of the database fails is a server error, never an
// empty page or an account not found, as if the member had no such mail. The
// rows run in order on one deployment, each putting back what it renamed.
func TestSearchReadFails(t *testing.T) {
	t.Parallel()

	// Given a member whose mail a search finds.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := strconv.FormatInt(connectGmail(t, deployment, api, member), 10)
	deployment.WaitForJobs(t)

	// Each renames what its read alone needs, or needs first, for the query.
	for _, c := range []struct{ name, query, table, column, logged string }{
		{"whether the account is the member's", "account=" + account, "connected_accounts", "user_id", "check account"},
		{"whether the label is the member's", "place=" + uuid.New().String(), "mailboxes", "is_label", "check labels"},
		{"the mailboxes of a view", "place=inbox", "mailboxes", "role", "list role mailboxes"},
		{"the messages found", "q=hello", "messages", "preview", "list found messages"},
		{"the conversations of the messages found", "q=hello", "conversations", "participants", "read conversations"},
	} {
		t.Run(c.name, func(t *testing.T) {
			require.Equal(t, []string{"Hello"}, searchFor(t, api, member, "q=hello").subjects())
			rename := func(from, to string) {
				_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE "+c.table+" RENAME COLUMN "+from+" TO "+to)
				require.NoError(t, err)
			}
			rename(c.column, "gone")

			// When the member searches.
			request := jsonRequest(t, http.MethodGet, api.URL.JoinPath(searchPath).String()+"?"+c.query, "")
			status, body := sendRequest(t, member, servertest.ExpectStatus(request, http.StatusInternalServerError))
			rename("gone", c.column)

			// Then the search failed, and the log says at which read.
			assert.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.Contains(t, deployment.Logs(), c.logged)
		})
	}
}

// heldIndex is a proxy in front of Meilisearch that holds each search until
// the test lets the searches go; every other request passes.
type heldIndex struct {
	URL     string
	arrived chan struct{} // receives one for each search held
	gate    atomic.Pointer[chan struct{}]
}

// holdSearches starts a [heldIndex] in front of the Meilisearch at target,
// which stops when the test ends.
func holdSearches(t *testing.T, target string) *heldIndex {
	t.Helper()
	parsed, err := url.Parse(target)
	require.NoError(t, err)
	forward := httputil.NewSingleHostReverseProxy(parsed)
	// More than any test holds, so no search waits to say it arrived.
	held := &heldIndex{arrived: make(chan struct{}, 10)}
	held.hold()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/search") {
			gate := *held.gate.Load()
			select {
			case <-gate:
			default:
				held.arrived <- struct{}{}
			}
			select {
			case <-gate:
			case <-r.Context().Done():
				return
			}
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(server.Close)
	held.URL = server.URL
	return held
}

// hold makes the proxy hold every search from now on.
func (h *heldIndex) hold() {
	gate := make(chan struct{})
	h.gate.Store(&gate)
}

// release lets every held search go, and those that follow. It does nothing
// when they went already.
func (h *heldIndex) release() {
	gate := *h.gate.Load()
	select {
	case <-gate:
	default:
		close(gate)
	}
}

// A member runs at most two searches at once, each keeping its slot until it
// ends, whether or not its caller still waits. The subtests run in order, all
// but the last on one copy, before an index that holds its answers; each lets
// every search end.
func TestSearchRunning(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	held := holdSearches(t, deployment.StartCopy(t, servertest.CopyOptions{}).Config.Search.URL)
	api := deployment.StartCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_MEILISEARCH_URL": held.URL}})
	member, admin := deployment.Member(t), deployment.Admin(t)
	request := func(query string) *http.Request {
		return jsonRequest(t, http.MethodGet, api.URL.JoinPath(searchPath).String()+"?"+query, "")
	}
	// answered returns the answer to a search that must not reach the
	// index, where the test would hold it.
	answered := func(t *testing.T, away <-chan awayAnswer) awayAnswer {
		t.Helper()
		select {
		case got := <-away:
			require.NoError(t, got.err)
			return got
		case <-held.arrived:
			held.release()
			require.FailNow(t, "the search reached the index")
			return awayAnswer{}
		}
	}
	finished := func(t *testing.T, aways ...<-chan awayAnswer) {
		t.Helper()
		for _, away := range aways {
			got := <-away
			require.NoError(t, got.err)
			assert.Equal(t, http.StatusOK, got.status, string(got.body))
		}
	}
	// running sends a search with client, and returns once the index holds
	// it.
	running := func(t *testing.T, client *http.Client, sent *http.Request) <-chan awayAnswer {
		t.Helper()
		away := sendAway(client, sent)
		select {
		case <-held.arrived:
		case got := <-away:
			held.release()
			require.FailNow(t, "the search did not reach the index", "%d %s %v", got.status, got.body, got.err)
		}
		return away
	}

	t.Run("a third is refused until one ends", func(t *testing.T) {
		first, second := running(t, member, request("q=word")), running(t, member, request("q=word"))

		third := answered(t, sendAway(member, request("q=word")))
		held.release()
		finished(t, first, second)
		again := <-sendAway(member, request("q=word"))

		require.Equal(t, http.StatusTooManyRequests, third.status, string(third.body))
		problem, _ := problemOf(t, third.body)
		assert.Equal(t, "/api/v0/problems/searches-running", problem)
		assert.Equal(t, "1", third.header.Get("Retry-After"))
		require.NoError(t, again.err)
		assert.Equal(t, http.StatusOK, again.status, string(again.body))
	})

	// What is wrong with the search comes first, so its answer says what to
	// correct, not to wait. The range is empty: its start is its end.
	t.Run("an empty range is refused as one", func(t *testing.T) {
		held.hold()
		first, second := running(t, member, request("q=word")), running(t, member, request("q=word"))

		got := answered(t, sendAway(member, request("since=2026-11-01T07%3A00%3A00%2B07%3A00&before=2026-11-01T00%3A00%3A00Z")))
		held.release()
		finished(t, first, second)

		require.Equal(t, http.StatusUnprocessableEntity, got.status, string(got.body))
		var problem struct{ Errors json.RawMessage }
		require.NoError(t, json.Unmarshal(got.body, &problem))
		assert.JSONEq(t, `[{"location":"query.before","message":"Choose an end after the start."}]`, string(problem.Errors))
	})

	t.Run("another member's runs beside them", func(t *testing.T) {
		held.hold()
		first, second := running(t, member, request("q=word")), running(t, member, request("q=word"))

		others := running(t, admin, request("q=word"))
		held.release()

		finished(t, first, second, others)
	})

	// Or a client that gives up and asks again would run any number.
	t.Run("one whose caller left keeps its slot", func(t *testing.T) {
		held.hold()
		for range 2 {
			ctx, leave := context.WithCancel(t.Context())
			away := running(t, member, request("q=word").WithContext(ctx))
			leave()
			require.ErrorIs(t, (<-away).err, context.Canceled)
		}

		third := answered(t, sendAway(member, request("q=word")))
		held.release()

		assert.Equal(t, http.StatusTooManyRequests, third.status, string(third.body))
	})

	// The search itself runs on past its request, so the request's own limit
	// answers, but only for some seconds: an index that never answers does not
	// hold the member's slots for good.
	t.Run("one slower than its request answers that the server is busy, then ends", func(t *testing.T) {
		held.hold()
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: time.Second, Settings: map[string]string{"AMPLOP_MEILISEARCH_URL": held.URL}})
		slow := func() *http.Request {
			request := jsonRequest(t, http.MethodGet, short.URL.JoinPath(searchPath).String()+"?q=word", "")
			return servertest.ExpectStatus(request, http.StatusServiceUnavailable)
		}

		// Whatever fails, or the copy would wait for the searches at its stop.
		defer held.release()

		first, second := running(t, member, slow()), running(t, member, slow())

		for _, away := range []<-chan awayAnswer{first, second} {
			got := <-away
			require.NoError(t, got.err)
			require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
			problem, _ := problemOf(t, got.body)
			assert.Equal(t, "/api/v0/problems/service-busy", problem)
		}
		// A slot is free again though the index still holds both searches. A
		// search ends within seconds; the limit is for a slow machine.
		require.Eventually(t, func() bool {
			next := <-sendAway(member, slow())
			return next.err == nil && next.status != http.StatusTooManyRequests
		}, 30*time.Second, 100*time.Millisecond, "the searches still hold their slots")
	})
}

// The background fetch's bodies reach search. The subtests run in order on
// one deployment, and none opens a message, which would fetch its content
// again; the last deletes some.
func TestSearchBodies(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	// Past the 1 MiB of text search reads of a message, in tags alone, so
	// its own words come first.
	tags := strings.Repeat("<b></b>", (1<<20)/len("<b></b>")+1)
	// A snippet of its own, so no word of a body reaches the index by it.
	const snippet = "x"
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Both", Snippet: snippet, Body: "plumword hidden pearword", HTML: "<p>cherryword shown pearword</p>"},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "File", Snippet: snippet, Raw: mimeMessage("File", "mixed",
				mimePart("See the file", "Content-Type: text/plain; charset=utf-8"),
				mimePart("JVBERi0xLjQK", "Content-Type: application/pdf; name=\"a.pdf\"", "Content-Disposition: attachment; filename=\"a.pdf\"", "Content-Transfer-Encoding: base64"))},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "Limit", Snippet: snippet, Body: "quinceword", HTML: "<p>damsonword</p>" + tags},
			{ID: "m4", Mailbox: alex, From: "blair@example.com", Subject: "Long", Snippet: snippet, Raw: longLatin1()},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	require.Empty(t, found(t, api, member, "q=cherryword"), "found before its body was fetched")
	fire(t, deployment, messageBodiesSchedule)
	deployment.WaitForJobs(t)

	for _, c := range []struct {
		name, query string
		want        []string
	}{
		{"a word the view shows", "q=cherryword", []string{"Both"}},
		{"a word of the alternative it hides", "q=plumword", []string{"Both"}},
		{"a file", "has=attachment", []string{"File"}},
		{"a word of a body past the limit", "q=damsonword", []string{"Limit"}},
		{"a word the limit left no room for", "q=quinceword", []string{}},
		{"a word of a body sent apart", "q=" + url.QueryEscape(longLatin1Words), []string{"Long"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, found(t, api, member, c.query))
		})
	}

	// The preview is cut from what the view shows, not its alternative.
	t.Run("a word of both", func(t *testing.T) {
		page := searchFor(t, api, member, "q=pearword")

		require.Len(t, page.Results, 1)
		assert.Equal(t, "cherryword shown pearword", page.Results[0].Match.Preview)
	})

	// A body the store lost leaves the message found by the rest of its
	// words.
	t.Run("a lost body", func(t *testing.T) {
		// 1. Delete the HTML while no job runs.
		id := messageIDs(t, deployment, account)["m1"]
		ref := messagecontent.Ref{Account: account, ID: blobOf(t, deployment, id, "text", "text/html")}
		require.NoError(t, contentStore(api).Delete(t.Context(), []messagecontent.Ref{ref}))

		// 2. Index the mail again: the lost word going proves that the
		// index read the content after 1.
		_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), searchRebuild)
		require.NoError(t, err)
		deployment.WaitForJobs(t)

		assert.Empty(t, found(t, api, member, "q=cherryword"))
		assert.Equal(t, []string{"Both"}, found(t, api, member, "q=plumword"))
	})
}

// A store that fails while search reads a body fails the rebuild, which
// keeps the words indexed before, rather than indexing the message without
// them.
func TestSearchStoreDown(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users:    []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Both", Snippet: "x", Body: "plumword"}},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	// The worker reaches the store through a proxy the test can stop: a
	// worker whose store is down from its start does not start.
	var down atomic.Bool
	forward := httputil.NewSingleHostReverseProxy(api.Config.S3.Endpoint)
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(store.Close)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker, Settings: map[string]string{"AMPLOP_S3_ENDPOINT": store.URL}})
	member := deployment.Member(t)
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	fire(t, deployment, messageBodiesSchedule)
	deployment.WaitForJobs(t)
	require.Equal(t, []string{"Both"}, found(t, api, member, "q=plumword"))

	down.Store(true)
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), searchRebuild)
	require.NoError(t, err)
	deployment.WaitForJobs(t, "amplop.search-member-rebuild", "amplop.search-rebuild-schedule")
	assert.Contains(t, deployment.Logs(), `msg="search member rebuild failed"`)

	assert.Equal(t, []string{"Both"}, found(t, api, member, "q=plumword"))
}
