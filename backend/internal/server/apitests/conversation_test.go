package apitests

import (
	"net/http"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
)

// A member reads their conversations: a place's page, how many are newer,
// every place with its unread count, and one conversation with its
// messages. The subtests run in order on one deployment; none changes
// what the others read.
func TestConversationReads(t *testing.T) {
	t.Parallel()

	// Given an account with a label inside another and two labels a
	// dictionary lists the other way round, a conversation of a message,
	// Alex's reply to it and a draft, in the inner label and those two, and
	// an older one in the inbox.
	const alex = "alex@example.com"
	now := microtime.Now()
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Labels: []googleemulator.Label{
			{ID: "Label_1", Mailbox: alex, Name: "Work"},
			{ID: "Label_2", Mailbox: alex, Name: "Work/Projects"},
			{ID: "Label_3", Mailbox: alex, Name: "apple"},
			{ID: "Label_4", Mailbox: alex, Name: "Zeta"},
		},
		Messages: []googleemulator.Message{
			{
				ID: "m1", ThreadID: "t1", Mailbox: alex, From: "Blair <blair@example.com>", Subject: "Plans",
				MessageID: "<plans@example.com>", LabelIDs: []string{"INBOX", "UNREAD", "Label_2", "Label_3", "Label_4"}, Received: now.Add(-3 * time.Hour),
			},
			{
				ID: "m2", ThreadID: "t1", Mailbox: alex, From: "Alex <alex@example.com>", To: "blair@example.com", Subject: "Re: Plans",
				MessageID: "<reply@example.com>", InReplyTo: "<plans@example.com>", LabelIDs: []string{"SENT"}, Received: now.Add(-2 * time.Hour),
			},
			{ID: "m3", ThreadID: "t1", Mailbox: alex, From: alex, Subject: "Re: Plans", LabelIDs: []string{"DRAFT"}, Received: now.Add(-time.Hour)},
			{ID: "m4", ThreadID: "t2", Mailbox: alex, From: "casey@example.com", Subject: "Report", Received: now.Add(-4 * time.Hour)},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	require.Equal(t, 4, messageCount(t, deployment, account), "the draft is stored too")
	projects := uuid.MustParse(labelPlace(t, api, member, "Projects"))
	work := uuid.MustParse(labelPlace(t, api, member, "Work"))
	apple := uuid.MustParse(labelPlace(t, api, member, "apple"))
	zeta := uuid.MustParse(labelPlace(t, api, member, "Zeta"))
	inbox := listConversations(t, api, member, "place=inbox")
	require.Len(t, inbox, 2)
	plans, report := inbox[0], inbox[1]

	t.Run("list", func(t *testing.T) {
		accountQuery := "place=inbox&account=" + strconv.FormatInt(account, 10)
		firstPage := listConversations(t, api, member, "place=inbox&limit=1")
		nextPage := listConversations(t, api, member, "place=inbox&limit=1&before="+plans.Date.Format(time.RFC3339Nano)+"&beforeId="+plans.ID.String())
		inLabel := listConversations(t, api, member, "place="+projects.String())
		ofAccount := listConversations(t, api, member, accountQuery)

		// The newest first, each row made of the messages it shows: no draft.
		assert.Equal(t, "Plans", plans.Subject)
		assert.Equal(t, 2, plans.MessageCount)
		assert.True(t, plans.Unread)
		assert.True(t, plans.Inbox)
		assert.True(t, plans.Sent)
		assert.True(t, plans.AllMail)
		assert.False(t, plans.Starred)
		assert.Equal(t, []uuid.UUID{projects, zeta, apple}, plans.LabelIDs, "by name in code point order")
		require.Len(t, plans.Participants, 2)
		assert.Equal(t, "blair@example.com", plans.Participants[0].Address)
		assert.Equal(t, alex, plans.Participants[1].Address)
		assert.Equal(t, "Report", report.Subject)
		// A page continues from the last row of the one before.
		assert.Equal(t, []uuid.UUID{plans.ID}, idsOf(firstPage))
		assert.Equal(t, []uuid.UUID{report.ID}, idsOf(nextPage))
		assert.Equal(t, []uuid.UUID{plans.ID}, idsOf(inLabel))
		assert.Equal(t, []uuid.UUID{plans.ID, report.ID}, idsOf(ofAccount))
	})

	// A place or an account filter not the member's is not found, and a
	// place or a cursor that is none is refused at its parameter.
	t.Run("list refused", func(t *testing.T) {
		for _, c := range []struct {
			name, query       string
			status            int
			problem, location string
		}{
			{"another label", "place=" + uuid.New().String(), http.StatusNotFound, "label-not-found", ""},
			{"another account", "place=inbox&account=" + strconv.FormatInt(account+1000, 10), http.StatusNotFound, "connected-account-not-found", ""},
			{"no place", "place=drafts", http.StatusUnprocessableEntity, "validation-error", "query.place"},
			{"an id alone", "place=inbox&beforeId=" + plans.ID.String(), http.StatusUnprocessableEntity, "validation-error", "query.before"},
		} {
			t.Run(c.name, func(t *testing.T) {
				status, raw := sendJSON(t, member, http.MethodGet, api.URL.JoinPath("/api/v0/conversations").String()+"?"+c.query, "")

				require.Equal(t, c.status, status, string(raw))
				problem, location := problemOf(t, raw)
				assert.Equal(t, "/api/v0/problems/"+c.problem, problem)
				assert.Equal(t, c.location, location)
			})
		}
	})

	t.Run("new count", func(t *testing.T) {
		count := func(after string) int {
			var counted struct{ Data struct{ Count int } }
			getJSON(t, member, api.URL.JoinPath("/api/v0/conversations/new-count").String()+"?place=inbox&after="+after, http.StatusOK, &counted)
			return counted.Data.Count
		}

		afterReport := count(report.Date.Format(time.RFC3339Nano))
		afterPlans := count(plans.Date.Format(time.RFC3339Nano))
		status, raw := sendJSON(t, member, http.MethodGet, api.URL.JoinPath("/api/v0/conversations/new-count").String()+"?place=inbox&after=0001-01-01T00:00:00Z", "")

		assert.Equal(t, 1, afterReport)
		assert.Zero(t, afterPlans)
		require.Equal(t, http.StatusUnprocessableEntity, status, string(raw))
		_, location := problemOf(t, raw)
		assert.Equal(t, "query.after", location)
	})

	t.Run("places", func(t *testing.T) {
		var list struct {
			Data struct {
				Places []struct {
					AccountID int64 `json:"accountId"`
					Place     string
					Name      *string
					Parent    *uuid.UUID
					Unread    int
				}
			}
		}

		getJSON(t, member, api.URL.JoinPath("/api/v0/places").String(), http.StatusOK, &list)

		// The views first, then the labels by name in code point order, each
		// with its parent.
		places := list.Data.Places
		require.Len(t, places, 10)
		var names []string
		for _, p := range places {
			assert.Equal(t, account, p.AccountID)
			names = append(names, p.Place)
		}
		assert.Equal(t, []string{"inbox", "starred", "sent", "all", "spam", "trash", projects.String(), work.String(), zeta.String(), apple.String()}, names)
		for _, view := range places[:6] {
			assert.Nil(t, view.Name, view.Place)
			assert.Nil(t, view.Parent, view.Place)
		}
		assert.Equal(t, 1, places[0].Unread, "inbox")
		require.NotNil(t, places[6].Name)
		assert.Equal(t, "Projects", *places[6].Name)
		assert.Equal(t, &work, places[6].Parent)
		assert.Equal(t, 1, places[6].Unread)
		require.NotNil(t, places[7].Name)
		assert.Equal(t, "Work", *places[7].Name)
		assert.Nil(t, places[7].Parent)
		assert.Zero(t, places[7].Unread)
	})

	t.Run("read", func(t *testing.T) {
		var read struct {
			Data struct {
				Conversation listedConversation
				Messages     []struct {
					ID       uuid.UUID
					Subject  string
					Sent     bool
					LabelIDs []uuid.UUID `json:"labelIds"`
					Answers  *uuid.UUID
				}
				ProviderURL *string `json:"providerUrl"`
			}
		}

		getJSON(t, member, api.URL.JoinPath("/api/v0/conversations", plans.ID.String()).String(), http.StatusOK, &read)
		status, raw := sendJSON(t, member, http.MethodGet, api.URL.JoinPath("/api/v0/conversations", uuid.New().String()).String(), "")

		// The draft left out, the oldest first, the reply linked to what it
		// answers.
		assert.Equal(t, plans.ID, read.Data.Conversation.ID)
		messages := read.Data.Messages
		require.Len(t, messages, 2)
		assert.Equal(t, "Plans", messages[0].Subject)
		assert.False(t, messages[0].Sent)
		assert.Equal(t, []uuid.UUID{projects, zeta, apple}, messages[0].LabelIDs, "by name in code point order")
		assert.Nil(t, messages[0].Answers)
		assert.Equal(t, "Re: Plans", messages[1].Subject)
		assert.True(t, messages[1].Sent)
		assert.Equal(t, &messages[0].ID, messages[1].Answers)
		require.NotNil(t, read.Data.ProviderURL)
		assert.Equal(t, "https://mail.google.com/mail/?authuser=alex%40example.com#all/t1", *read.Data.ProviderURL)
		require.Equal(t, http.StatusNotFound, status, string(raw))
		problem, _ := problemOf(t, raw)
		assert.Equal(t, "/api/v0/problems/conversation-not-found", problem)
	})
}

// idsOf returns the ID of each of conversations, in order.
func idsOf(conversations []listedConversation) []uuid.UUID {
	ids := make([]uuid.UUID, 0, len(conversations))
	for _, c := range conversations {
		ids = append(ids, c.ID)
	}
	return ids
}
