package apitests

import (
	"context"
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/gmail/v1"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/provider"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
)

// The paths of the two operations that change conversations.
const (
	conversationActionsPath = "/api/v0/conversations/actions"
	conversationChangesPath = "/api/v0/conversations/changes"
)

// changed is what a test reads of an action's or a change's answer.
type changed struct {
	Conversations []listedConversation
	Refused       []struct {
		ID     uuid.UUID
		Reason string
	}
	Undo   json.RawMessage
	Places *[]json.RawMessage
}

// changeConversations sends body to the operation at path, as member
// through api, and returns the answer's status, its body, and what it
// changed, empty unless the status is 200.
func changeConversations(t testing.TB, api *servertest.Copy, member *http.Client, path, body string) (int, []byte, changed) {
	t.Helper()
	status, raw := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(path).String(), body)
	var answer struct{ Data changed }
	if status == http.StatusOK {
		require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
	}
	return status, raw, answer.Data
}

// applyAction applies action to ids as member through api, requires a 200,
// and returns what it changed.
func applyAction(t testing.TB, api *servertest.Copy, member *http.Client, action string, ids ...uuid.UUID) changed {
	t.Helper()
	status, raw, answer := changeConversations(t, api, member, conversationActionsPath, actionBody(t, action, ids))
	require.Equal(t, http.StatusOK, status, string(raw))
	return answer
}

// actionBody returns the body of an action applied to ids.
func actionBody(t testing.TB, action string, ids []uuid.UUID) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"action": action, "ids": ids})
	require.NoError(t, err)
	return string(body)
}

// appliedAway applies action to ids as member through api on a goroutine
// of its own, as [sendAway] does, and returns where its answer arrives.
func appliedAway(t testing.TB, api *servertest.Copy, member *http.Client, action string, ids ...uuid.UUID) <-chan awayAnswer {
	t.Helper()
	target := api.URL.JoinPath(conversationActionsPath).String()
	return sendAway(member, jsonRequest(t, http.MethodPost, target, actionBody(t, action, ids)))
}

// appliedOf requires a, an action's answer, to be a 200, and returns what
// it changed.
func appliedOf(t testing.TB, a awayAnswer) changed {
	t.Helper()
	require.NoError(t, a.err)
	require.Equal(t, http.StatusOK, a.status, string(a.body))
	var applied struct{ Data changed }
	require.NoError(t, json.Unmarshal(a.body, &applied), string(a.body))
	return applied.Data
}

// undo sends the changes of answer's undo as member through api, requires
// a 200, and returns what they changed.
func undo(t testing.TB, api *servertest.Copy, member *http.Client, answer changed) changed {
	t.Helper()
	status, raw, undone := changeConversations(t, api, member, conversationChangesPath, `{"changes":`+string(answer.Undo)+`}`)
	require.Equal(t, http.StatusOK, status, string(raw))
	return undone
}

// syncReports returns the sync report of each of member's accounts, by
// account, as api lists them.
func syncReports(t testing.TB, api *servertest.Copy, member *http.Client) map[int64]any {
	t.Helper()
	reports := map[int64]any{}
	for _, account := range listAccounts(t, api, member) {
		reports[account.ID] = account.Sync
	}
	return reports
}

// changeSeed is two Google accounts, alex's with a label and eleven
// conversations, blair's with a label and one; each conversation is a
// thread of the same number.
func changeSeed() googleemulator.Seed {
	const alex, blair = "alex@example.com", "blair@example.com"
	now := microtime.Now()
	unread := []string{"INBOX", "UNREAD"}
	return googleemulator.Seed{
		Users:   []googleemulator.User{{Email: alex, Name: "Alex"}, {Email: blair, Name: "Blair"}},
		Clients: []googleemulator.Client{mailApp},
		Labels: []googleemulator.Label{
			{ID: "Label_1", Mailbox: alex, Name: "Work"},
			{ID: "Label_2", Mailbox: blair, Name: "Home"},
		},
		Messages: []googleemulator.Message{
			{ID: "m1", ThreadID: "t1", Mailbox: alex, From: blair, Subject: "Plans", LabelIDs: unread, Received: now.Add(-2 * time.Hour)},
			{ID: "m2", ThreadID: "t1", Mailbox: alex, From: blair, Subject: "Re: Plans", LabelIDs: unread, Received: now.Add(-time.Hour)},
			{ID: "m3", ThreadID: "t2", Mailbox: alex, From: blair, Subject: "Other", LabelIDs: unread, Received: now.Add(-3 * time.Hour)},
			{ID: "m4", ThreadID: "t3", Mailbox: alex, From: blair, Subject: "Gone", Received: now.Add(-4 * time.Hour)},
			{ID: "m5", ThreadID: "t4", Mailbox: alex, From: blair, Subject: "Fails", Received: now.Add(-5 * time.Hour)},
			{ID: "m6", ThreadID: "t5", Mailbox: alex, From: blair, Subject: "Slow", LabelIDs: unread, Received: now.Add(-6 * time.Hour)},
			{ID: "m7", ThreadID: "t6", Mailbox: alex, From: blair, Subject: "Quick", LabelIDs: unread, Received: now.Add(-7 * time.Hour)},
			{ID: "m8", ThreadID: "t7", Mailbox: blair, From: alex, Subject: "Blair's", LabelIDs: unread, Received: now.Add(-time.Hour)},
			{ID: "m9", ThreadID: "t8", Mailbox: alex, From: blair, Subject: "Trashed", LabelIDs: []string{"INBOX"}, Received: now.Add(-9 * time.Hour)},
			{ID: "m10", ThreadID: "t8", Mailbox: alex, From: blair, Subject: "Re: Trashed", LabelIDs: []string{"TRASH", "UNREAD"}, Received: now.Add(-8 * time.Hour)},
			{ID: "m11", ThreadID: "t9", Mailbox: alex, From: blair, Subject: "Fresh", LabelIDs: unread, Received: now.Add(-10 * time.Hour)},
			{ID: "m12", ThreadID: "t10", Mailbox: alex, From: blair, Subject: "Unlisted", LabelIDs: unread, Received: now.Add(-11 * time.Hour)},
			{ID: "m13", ThreadID: "t11", Mailbox: alex, From: blair, Subject: "Vanished", LabelIDs: unread, Received: now.Add(-12 * time.Hour)},
			{ID: "m14", ThreadID: "t12", Mailbox: alex, From: blair, Subject: "Kept", LabelIDs: unread, Received: now.Add(-13 * time.Hour)},
		},
	}
}

// A member changes their conversations at Gmail, and amplop holds what
// Gmail answered. The subtests run in order on one deployment, with two
// accounts; each works on conversations no later one reads, or undoes what
// it changed in amplop; "access removed" stops blair's account, and the
// last alex's.
func TestConversationChange(t *testing.T) {
	t.Parallel()
	seed := changeSeed()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	connect := connectedAccountsPath + "/google"
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "alex@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "blair@example.com"))
	deployment.WaitForJobs(t)
	accounts := listAccounts(t, api, member)
	require.Len(t, accounts, 2)
	blairAccount := accounts[1].ID
	alexMail := gmailAs(t, deployment, "alex@example.com")
	blairMail := gmailAs(t, deployment, "blair@example.com")
	inbox := conversationsIn(t, api, member, "inbox")
	work := labelPlace(t, api, member, "Work")

	// An action changes Gmail, and amplop to what Gmail answered; star and
	// unread mark the newest message alone; the undo puts it back. The
	// account's sync state is kept.
	t.Run("actions", func(t *testing.T) {
		plans := inbox["Plans"]
		// A write that set the sync state's time would show.
		deployment.Clock.Advance(time.Minute)
		before := syncReports(t, api, member)

		archived := applyAction(t, api, member, "archive", plans.ID)
		gmailArchived := gmailLabels(t, alexMail, "m1")
		listedArchived := conversationsIn(t, api, member, "inbox")
		unarchived := undo(t, api, member, archived)
		starred := applyAction(t, api, member, "star", plans.ID)
		gmailStarred := [][]string{gmailLabels(t, alexMail, "m1"), gmailLabels(t, alexMail, "m2")}
		applyAction(t, api, member, "read", plans.ID)
		markedUnread := applyAction(t, api, member, "unread", plans.ID)
		gmailUnread := [][]string{gmailLabels(t, alexMail, "m1"), gmailLabels(t, alexMail, "m2")}
		unstarred := undo(t, api, member, starred)

		require.Len(t, archived.Conversations, 1)
		assert.False(t, archived.Conversations[0].Inbox)
		assert.True(t, archived.Conversations[0].AllMail)
		assert.Empty(t, archived.Refused)
		assert.NotContains(t, gmailArchived, "INBOX")
		assert.NotContains(t, listedArchived, "Plans")
		require.Len(t, unarchived.Conversations, 1)
		assert.True(t, unarchived.Conversations[0].Inbox)
		require.Len(t, starred.Conversations, 1)
		assert.True(t, starred.Conversations[0].Starred)
		assert.NotContains(t, gmailStarred[0], "STARRED")
		assert.Contains(t, gmailStarred[1], "STARRED")
		require.Len(t, markedUnread.Conversations, 1)
		assert.True(t, markedUnread.Conversations[0].Unread)
		assert.NotContains(t, gmailUnread[0], "UNREAD")
		assert.Contains(t, gmailUnread[1], "UNREAD")
		require.Len(t, unstarred.Conversations, 1)
		assert.False(t, unstarred.Conversations[0].Starred)
		assert.True(t, slices.Contains(gmailLabels(t, alexMail, "m1"), "INBOX"))
		assert.Equal(t, before, syncReports(t, api, member))
	})

	// The poll that follows an action finds Gmail's record of it, which
	// amplop already holds.
	t.Run("a poll after", func(t *testing.T) {
		other := inbox["Other"]

		archived := applyAction(t, api, member, "archive", other.ID)
		syncNow(t, deployment)
		polled := conversationsIn(t, api, member, "all")
		listedInbox := conversationsIn(t, api, member, "inbox")
		undo(t, api, member, archived)

		assert.Contains(t, polled, "Other")
		assert.False(t, polled["Other"].Inbox)
		assert.NotContains(t, listedInbox, "Other")
		assert.Contains(t, conversationsIn(t, api, member, "inbox"), "Other")
	})

	// One action reaches each account's Gmail with that account's access.
	t.Run("two accounts", func(t *testing.T) {
		ids := []uuid.UUID{inbox["Other"].ID, inbox["Blair's"].ID}

		read := applyAction(t, api, member, "read", ids...)
		gmailRead := [][]string{gmailLabels(t, alexMail, "m3"), gmailLabels(t, blairMail, "m8")}
		undo(t, api, member, read)

		assert.Equal(t, ids, idsOf(read.Conversations))
		assert.Empty(t, read.Refused)
		for _, conversation := range read.Conversations {
			assert.False(t, conversation.Unread)
		}
		assert.NotContains(t, gmailRead[0], "UNREAD")
		assert.NotContains(t, gmailRead[1], "UNREAD")
	})

	// An account that fails for amplop's own reason fails the action, but
	// not what another account's Gmail had already changed: amplop writes
	// that all the same.
	t.Run("one account fails", func(t *testing.T) {
		// Given an action whose change is held at alex's Gmail, while the
		// write of blair's waits for a lock on that account's sync state.
		holder, err := deployment.DB.Begin(t.Context())
		require.NoError(t, err)
		defer func() { _ = holder.Rollback(context.Background()) }()
		_, err = holder.Exec(t.Context(), "SELECT 1 FROM sync_states WHERE connected_account_id = $1 FOR UPDATE", blairAccount)
		require.NoError(t, err)
		held := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t12/modify")
		request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(conversationActionsPath).String(),
			actionBody(t, "read", []uuid.UUID{inbox["Kept"].ID, inbox["Blair's"].ID}))
		answered := sendAway(member, servertest.ExpectStatus(request, http.StatusInternalServerError))
		held.Accepted(t)
		postgrestest.WaitForLockBy(t, deployment.DB, "amplop all worker", "the write of blair's account did not wait")

		// When the database ends blair's write, and alex's Gmail answers
		// after that. The session is idle once amplop has the error and
		// rolled the write back.
		var writer int32
		err = deployment.DB.QueryRow(t.Context(), "SELECT pid FROM pg_stat_activity WHERE $1::int = ANY (pg_blocking_pids(pid))",
			holder.Conn().PgConn().PID()).Scan(&writer)
		require.NoError(t, err)
		_, err = deployment.DB.Exec(t.Context(), "SELECT pg_cancel_backend($1)", writer)
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			var idle bool
			err := deployment.DB.QueryRow(t.Context(), "SELECT state = 'idle' FROM pg_stat_activity WHERE pid = $1", writer).Scan(&idle)
			return err == nil && idle
		}, 10*time.Second, 10*time.Millisecond, "blair's write did not fail")
		held.Release(t)
		got := <-answered

		// Then the action fails, and amplop shows alex's conversation as
		// Gmail has it, and blair's as before.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusInternalServerError, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/internal-error", problem)
		listed := conversationsIn(t, api, member, "inbox")
		assert.False(t, listed["Kept"].Unread)
		assert.True(t, listed["Blair's"].Unread)
	})

	// A change adds and removes places and sets marks as it is; a label of
	// another account is not found, and a change that is none is refused
	// at its field.
	t.Run("changes", func(t *testing.T) {
		plans := inbox["Plans"].ID.String()
		home := labelPlace(t, api, member, "Home")

		status, raw, changedPlans := changeConversations(t, api, member, conversationChangesPath,
			`{"changes":[{"ids":["`+plans+`"],"add":["`+work+`"],"remove":["inbox"],"starred":true}]}`)
		gmailChanged := [][]string{gmailLabels(t, alexMail, "m1"), gmailLabels(t, alexMail, "m2")}
		undone := undo(t, api, member, changedPlans)
		otherLabel, otherRaw, _ := changeConversations(t, api, member, conversationChangesPath,
			`{"changes":[{"ids":["`+plans+`"],"add":["`+home+`"]}]}`)

		require.Equal(t, http.StatusOK, status, string(raw))
		require.Len(t, changedPlans.Conversations, 1)
		assert.Equal(t, []uuid.UUID{uuid.MustParse(work)}, changedPlans.Conversations[0].LabelIDs)
		assert.False(t, changedPlans.Conversations[0].Inbox)
		assert.True(t, changedPlans.Conversations[0].Starred)
		assert.ElementsMatch(t, []string{"Label_1"}, without(gmailChanged[0], "UNREAD"))
		assert.ElementsMatch(t, []string{"Label_1", "STARRED"}, without(gmailChanged[1], "UNREAD"))
		require.Len(t, undone.Conversations, 1)
		assert.Empty(t, undone.Conversations[0].LabelIDs)
		assert.True(t, undone.Conversations[0].Inbox)
		assert.False(t, undone.Conversations[0].Starred)
		require.Equal(t, http.StatusNotFound, otherLabel, string(otherRaw))
		problem, _ := problemOf(t, otherRaw)
		assert.Equal(t, "/api/v0/problems/label-not-found", problem)

		for _, c := range []struct{ name, changes, location string }{
			{"a view that follows", `[{"ids":["` + plans + `"],"add":["sent"]}]`, "body.changes[0].add[0]"},
			{"a place twice", `[{"ids":["` + plans + `"],"add":["inbox"],"remove":["inbox"]}]`, "body.changes[0]"},
			{"nothing", `[{"ids":["` + plans + `"]}]`, "body.changes[0]"},
			{"a conversation twice", `[{"ids":["` + plans + `"],"add":["inbox"]},{"ids":["` + plans + `"],"unread":true}]`, "body.changes[1].ids"},
			// 26 in all, one more than an action takes, though each change
			// is within its own limit.
			{"too many in all", `[{"ids":[` + someIDs(13) + `],"starred":true},{"ids":[` + someIDs(13) + `],"starred":true}]`, "body.changes"},
		} {
			t.Run(c.name, func(t *testing.T) {
				status, raw, _ := changeConversations(t, api, member, conversationChangesPath, `{"changes":`+c.changes+`}`)

				require.Equal(t, http.StatusUnprocessableEntity, status, string(raw))
				_, location := problemOf(t, raw)
				assert.Equal(t, c.location, location)
			})
		}
	})

	// A message Gmail answers with a label made since the last sync, e.g.
	// in the member's own mail app, brings the label: amplop lists the
	// labels once more and saves it, with the conversation in it. The
	// count of label lists shows no sync listed it first.
	t.Run("a new label", func(t *testing.T) {
		fresh := inbox["Fresh"].ID
		made, err := alexMail.Users.Labels.Create("me", &gmail.Label{Name: "Late"}).Do()
		require.NoError(t, err)
		_, err = alexMail.Users.Messages.Modify("me", "m11", &gmail.ModifyMessageRequest{AddLabelIds: []string{made.Id}}).Do()
		require.NoError(t, err)
		listed := deployment.Gmail.Requests(http.MethodGet, labelsPath)

		read := applyAction(t, api, member, "read", fresh)

		assert.Equal(t, listed+1, deployment.Gmail.Requests(http.MethodGet, labelsPath), "the labels listed once more")
		require.Empty(t, read.Refused)
		require.Len(t, read.Conversations, 1)
		late := uuid.MustParse(labelPlace(t, api, member, "Late"))
		assert.Equal(t, []uuid.UUID{late}, read.Conversations[0].LabelIDs)
		assert.Contains(t, conversationsIn(t, api, member, late.String()), "Fresh")
	})

	// When listing the labels again fails, nothing is written: the
	// conversation the action changed is refused as failed and shows as
	// before, one Gmail no longer has keeps its own refusal, and the label
	// is not saved.
	t.Run("a new label not listed", func(t *testing.T) {
		unlisted, vanished := inbox["Unlisted"].ID, inbox["Vanished"].ID
		made, err := alexMail.Users.Labels.Create("me", &gmail.Label{Name: "Unlisted"}).Do()
		require.NoError(t, err)
		_, err = alexMail.Users.Messages.Modify("me", "m12", &gmail.ModifyMessageRequest{AddLabelIds: []string{made.Id}}).Do()
		require.NoError(t, err)
		require.NoError(t, alexMail.Users.Threads.Delete("me", "t11").Do())
		held := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)

		answered := appliedAway(t, api, member, "read", unlisted, vanished)
		held.Answer(t, http.StatusBadRequest)
		refused := appliedOf(t, <-answered)

		assert.Empty(t, refused.Conversations)
		var reasons []string
		for _, r := range refused.Refused {
			reasons = append(reasons, r.ID.String()+" "+r.Reason)
		}
		assert.Equal(t, []string{unlisted.String() + " failed", vanished.String() + " not-found"}, reasons)
		assert.True(t, conversationsIn(t, api, member, "inbox")["Unlisted"].Unread)
		var names []string
		for _, saved := range placeNames(t, api, member) {
			names = append(names, saved.Name)
		}
		assert.NotContains(t, names, "Unlisted")
	})

	// Undoing Trash on a thread with a reply already in Trash brings the
	// whole thread back to the inbox, and leaves the reply unread: only
	// the row's reading of it changed.
	t.Run("partly in Trash", func(t *testing.T) {
		trashed := inbox["Trashed"]
		require.False(t, trashed.Unread, "the reply in Trash is not read into the row")

		applied := applyAction(t, api, member, "trash", trashed.ID)
		undone := undo(t, api, member, applied)
		reply, err := alexMail.Users.Messages.Get("me", "m10").Format("minimal").Do()
		require.NoError(t, err)

		require.Len(t, applied.Conversations, 1)
		assert.True(t, applied.Conversations[0].Unread, "in Trash, the row reads the reply")
		require.Len(t, undone.Conversations, 1)
		assert.True(t, undone.Conversations[0].Inbox)
		assert.True(t, undone.Conversations[0].Unread)
		assert.NotContains(t, conversationsIn(t, api, member, "trash"), "Trashed")
		assert.Contains(t, reply.LabelIds, "UNREAD")
		assert.NotContains(t, reply.LabelIds, "TRASH")
	})

	// A thread Gmail does not change within the budget is refused as
	// failed, and the ones it changed in time are written: a copy whose
	// requests have 4 seconds keeps 3 for the writes and the answer, so
	// Gmail has 1.
	t.Run("budget", func(t *testing.T) {
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		quick, slow := inbox["Quick"].ID, inbox["Slow"].ID
		held := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t5/modify")

		read := applyAction(t, short, member, "read", quick, slow)
		held.Release(t)

		assert.Equal(t, []uuid.UUID{quick}, idsOf(read.Conversations))
		require.Len(t, read.Refused, 1)
		assert.Equal(t, slow, read.Refused[0].ID)
		assert.Equal(t, "failed", read.Refused[0].Reason)
		assert.False(t, conversationsIn(t, api, member, "inbox")["Quick"].Unread)
	})

	// An action's first calls stay within the budget too: one that does not
	// answer refuses the conversation as failed, with time left to answer
	// the places, which an action out of time leaves out. The log blames no
	// step of amplop's own for the provider's wait.
	t.Run("first calls slow", func(t *testing.T) {
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		for _, c := range []struct{ name, method, path string }{
			{"the access token", http.MethodPost, tokenPath},
			{"the version read", http.MethodGet, profilePath},
		} {
			t.Run(c.name, func(t *testing.T) {
				held := deployment.Gmail.Hold(t, c.method, c.path)

				applied := applyAction(t, short, member, "star", inbox["Plans"].ID)
				held.Release(t)

				assert.Empty(t, applied.Conversations)
				require.Len(t, applied.Refused, 1)
				assert.Equal(t, "failed", applied.Refused[0].Reason)
				assert.NotNil(t, applied.Places)
			})
		}
		assert.NotContains(t, short.Logs(), provider.ErrOwnStepOutOfTime.Error(), "the log blames amplop for the provider's wait")
	})

	// A thread whose access token Gmail refuses is not asked about once
	// another thread of its account has used the budget up: both are
	// refused as failed, and the log says that the account's state was not
	// asked, blaming no step of amplop's own.
	t.Run("refused token while another thread is slow", func(t *testing.T) {
		// Given an action on two conversations of one account, each one's
		// call held at Gmail.
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		quick, slow := inbox["Quick"].ID, inbox["Slow"].ID
		heldSlow := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t5/modify")
		heldQuick := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t6/modify")
		answered := appliedAway(t, short, member, "read", quick, slow)

		// When Gmail refuses the access token of one, and does not answer
		// the other within the budget.
		heldQuick.Answer(t, http.StatusUnauthorized)
		got := <-answered
		heldSlow.Release(t)

		// Then both are refused as failed, and the log says that the state
		// was not asked, which it does only after a refusal that came
		// within the budget, and names no step of amplop's own.
		applied := appliedOf(t, got)
		assert.Empty(t, applied.Conversations)
		require.Len(t, applied.Refused, 2)
		assert.Equal(t, "failed", applied.Refused[0].Reason)
		assert.Equal(t, "failed", applied.Refused[1].Reason)
		assert.Contains(t, short.Logs(),
			`msg="conversation account state not asked" account_id=`+strconv.FormatInt(accounts[0].ID, 10)+` err="provider budget spent: `,
			"the skip was not logged, or Gmail's refusal came after the budget: the log then has no \"provider refused the access token\"")
		assert.NotContains(t, short.Logs(), provider.ErrOwnStepOutOfTime.Error(), "the log blames amplop for Gmail's wait")
		assert.Contains(t, short.Logs(), provider.ErrAccessTokenRefused.Error(), "the refusal has no line")
	})

	// Asking for the account's state after a refused access token stays
	// within the budget too: Google's token endpoint not answering refuses
	// as failed, with time left to answer what Gmail changed and the places,
	// which an action out of time leaves out.
	t.Run("account state slow after a refused token", func(t *testing.T) {
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		plans, slow := inbox["Plans"].ID, inbox["Slow"].ID
		for _, c := range []struct {
			name, method, path string
			changed            []uuid.UUID
			refused            []string
		}{
			{"at the version read", http.MethodGet, profilePath, []uuid.UUID{}, []string{plans.String() + " failed", slow.String() + " failed"}},
			{"at a thread's call", http.MethodPost, messagesPath + "/m6/modify", []uuid.UUID{plans}, []string{slow.String() + " failed"}},
		} {
			t.Run(c.name, func(t *testing.T) {
				// Given an action whose call is held at Gmail.
				held := deployment.Gmail.Hold(t, c.method, c.path)
				before := len(short.Logs())
				answered := appliedAway(t, short, member, "star", plans, slow)
				held.Accepted(t)

				// When Gmail refuses its access token, and Google's token
				// endpoint does not answer.
				token := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)
				held.Answer(t, http.StatusUnauthorized)
				got := <-answered
				token.Release(t)

				// Then the action answers what changed and what did not, and
				// the log names Gmail's refusal beside the endpoint's silence.
				applied := appliedOf(t, got)
				assert.Contains(t, short.Logs()[before:], provider.ErrAccessTokenRefused.Error())
				assert.Contains(t, short.Logs()[before:], `level=WARN msg="conversation action stopped"`)
				assert.Equal(t, c.changed, idsOf(applied.Conversations))
				var reasons []string
				for _, r := range applied.Refused {
					reasons = append(reasons, r.ID.String()+" "+r.Reason)
				}
				assert.Equal(t, c.refused, reasons)
				assert.NotNil(t, applied.Places)
			})
		}
		applyAction(t, api, member, "unstar", plans)
	})

	// A client that leaves does not stop the action it asked for: amplop
	// shows what Gmail had changed by then, and what it changes after.
	t.Run("client left", func(t *testing.T) {
		// Given an action on two conversations, one changed at Gmail, and
		// the other's change held there.
		plans, slow := inbox["Plans"].ID, inbox["Slow"].ID
		held := deployment.Gmail.Hold(t, http.MethodPost, messagesPath+"/m6/modify")
		ctx, leave := context.WithCancel(t.Context())
		defer leave()
		answered := sendAway(member, jsonRequest(t, http.MethodPost, api.URL.JoinPath(conversationActionsPath).String(),
			actionBody(t, "star", []uuid.UUID{plans, slow})).WithContext(ctx))
		held.Accepted(t)
		require.Eventually(t, func() bool { return slices.Contains(gmailLabels(t, alexMail, "m2"), "STARRED") },
			10*time.Second, 10*time.Millisecond, "Gmail did not change the first conversation")
		closed := strings.Count(api.Logs(), "status=499")

		// When the client leaves, and Gmail answers after that.
		leave()
		require.ErrorIs(t, (<-answered).err, context.Canceled)
		held.Release(t)

		// Then the request ends as one whose client left, with nothing
		// failed, and both conversations are changed.
		require.Eventually(t, func() bool { return strings.Count(api.Logs(), "status=499") > closed },
			10*time.Second, 10*time.Millisecond, "the request did not end")
		assert.NotContains(t, api.Logs(), "place counts after a conversation change failed")
		listed := conversationsIn(t, api, member, "inbox")
		assert.True(t, listed["Plans"].Starred)
		assert.True(t, listed["Slow"].Starred)
		applyAction(t, api, member, "unstar", plans, slow)
	})

	// An account whose version cannot be read changes nothing: its
	// conversations are refused as failed before any call.
	t.Run("version unread", func(t *testing.T) {
		held := deployment.Gmail.Hold(t, http.MethodGet, "/gmail/v1/users/me/profile")

		answered := appliedAway(t, api, member, "star", inbox["Other"].ID)
		held.Answer(t, http.StatusBadRequest)
		refused := appliedOf(t, <-answered)

		assert.Empty(t, refused.Conversations)
		require.Len(t, refused.Refused, 1)
		assert.Equal(t, "failed", refused.Refused[0].Reason)
		assert.NotContains(t, gmailLabels(t, alexMail, "m3"), "STARRED")
	})

	// An access token Gmail refuses once, with the account as it was, is a
	// failure like any other: trying again may work.
	t.Run("access token refused once", func(t *testing.T) {
		held := deployment.Gmail.Hold(t, http.MethodGet, profilePath)

		answered := appliedAway(t, api, member, "star", inbox["Other"].ID)
		held.Answer(t, http.StatusUnauthorized)
		refused := appliedOf(t, <-answered)

		assert.Empty(t, refused.Conversations)
		require.Len(t, refused.Refused, 1)
		assert.Equal(t, "failed", refused.Refused[0].Reason)
	})

	// A change Gmail made in part, whose second call meets a refused access
	// token, is not refused: amplop holds the part Gmail answered.
	t.Run("access token refused part way", func(t *testing.T) {
		// Archiving is one call on the thread, and the star, on the newest
		// message alone, a second.
		held := deployment.Gmail.Hold(t, http.MethodPost, messagesPath+"/m11/modify")

		answered := sendAway(member, jsonRequest(t, http.MethodPost, api.URL.JoinPath(conversationChangesPath).String(),
			`{"changes":[{"ids":["`+inbox["Fresh"].ID.String()+`"],"remove":["inbox"],"starred":true}]}`))
		held.Answer(t, http.StatusUnauthorized)
		partly := appliedOf(t, <-answered)

		assert.Empty(t, partly.Refused)
		require.Len(t, partly.Conversations, 1)
		assert.False(t, partly.Conversations[0].Inbox)
		assert.False(t, partly.Conversations[0].Starred)
	})

	// A change amplop cannot write fails the action, and the log still says
	// that Gmail refused the access token of another conversation.
	t.Run("change not written after a refused token", func(t *testing.T) {
		// Given an action on two conversations, the first one's call held at
		// Gmail.
		held := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t5/modify")
		request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(conversationActionsPath).String(),
			actionBody(t, "read", []uuid.UUID{inbox["Slow"].ID, inbox["Plans"].ID}))
		before := len(api.Logs())
		answered := sendAway(member, servertest.ExpectStatus(request, http.StatusInternalServerError))
		held.Accepted(t)

		// When Gmail refuses its access token, and the database cannot write
		// the change Gmail made to the second.
		_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE sync_states RENAME COLUMN position TO gone")
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := deployment.DB.Exec(context.Background(), "ALTER TABLE sync_states RENAME COLUMN gone TO position")
			assert.NoError(t, err)
		})
		held.Answer(t, http.StatusUnauthorized)
		got := <-answered

		// Then the action fails as an unexpected error, and the refusal has
		// its line.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusInternalServerError, got.status, string(got.body))
		assert.Contains(t, api.Logs()[before:], `level=WARN msg="conversation action failed at provider"`)
		assert.Contains(t, api.Logs()[before:], provider.ErrAccessTokenRefused.Error())
	})

	// When Gmail refuses the access token and amplop cannot read the
	// account to say why, the action fails, rather than refusing the
	// conversation for a reason nobody checked. What Gmail changed by then
	// is written all the same.
	t.Run("account state not readable after a refused token", func(t *testing.T) {
		for _, c := range []struct {
			name, method, path string
			plansUnread        bool
		}{
			{"at the version read", http.MethodGet, profilePath, true},
			{"at a thread's call", http.MethodPost, "/gmail/v1/users/me/threads/t5/modify", false},
		} {
			t.Run(c.name, func(t *testing.T) {
				// Given an action on two conversations, with a call for the
				// first held at Gmail.
				held := deployment.Gmail.Hold(t, c.method, c.path)
				before := len(api.Logs())
				request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(conversationActionsPath).String(),
					actionBody(t, "read", []uuid.UUID{inbox["Slow"].ID, inbox["Plans"].ID}))
				answered := sendAway(member, servertest.ExpectStatus(request, http.StatusInternalServerError))
				held.Accepted(t)

				// When Gmail refuses its access token while the database
				// cannot read the account's credential.
				_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE connected_accounts RENAME COLUMN refresh_token_ciphertext TO gone")
				require.NoError(t, err)
				t.Cleanup(func() {
					_, err := deployment.DB.Exec(context.Background(), "ALTER TABLE connected_accounts RENAME COLUMN gone TO refresh_token_ciphertext")
					assert.NoError(t, err)
				})
				held.Answer(t, http.StatusUnauthorized)
				got := <-answered

				// Then the action fails as an unexpected error, the refusal
				// has its line, and amplop shows the second conversation as
				// Gmail has it.
				require.NoError(t, got.err)
				require.Equal(t, http.StatusInternalServerError, got.status, string(got.body))
				problem, _ := problemOf(t, got.body)
				assert.Equal(t, "/api/v0/problems/internal-error", problem)
				assert.Contains(t, api.Logs()[before:], `level=WARN msg="conversation action failed at provider"`)
				assert.Equal(t, c.plansUnread, conversationsIn(t, api, member, "inbox")["Plans"].Unread)
			})
		}
	})

	// When recording that Google refused an account outlasts the budget, the
	// wait was amplop's own: that account's conversation is refused as
	// failed, the other account's change is kept, and the log names the
	// step. The test leaves blair's access removed at Google, as "access
	// removed" below does first.
	t.Run("access removal not recorded in time", func(t *testing.T) {
		// Given blair's access removed at Google, a copy with the times of
		// "budget", which has kept no access token, and blair's account
		// locked, so amplop can't record the refusal.
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, blairAccount))
		holder := takeLocks(t, deployment, "SELECT 1 FROM connected_accounts WHERE id = $1 FOR UPDATE", blairAccount)
		other, blairs := inbox["Other"].ID, inbox["Blair's"].ID

		// When the member marks a conversation of each account as read, and
		// the record waits past the budget.
		answered := appliedAway(t, short, member, "read", other, blairs)
		postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the refusal did not wait for the account")
		got := <-answered
		releaseGivenUp(t, deployment, holder)

		// Then blair's is refused as failed, the other is changed, and the
		// log says in which step.
		applied := appliedOf(t, got)
		undo(t, api, member, applied)
		assert.Equal(t, []uuid.UUID{other}, idsOf(applied.Conversations))
		require.Len(t, applied.Refused, 1)
		assert.Equal(t, blairs, applied.Refused[0].ID)
		assert.Equal(t, "failed", applied.Refused[0].Reason)
		assert.NotNil(t, applied.Places)
		assert.Contains(t, short.Logs(), `msg="conversation action stopped"`)
		assert.Contains(t, short.Logs(), "provider budget ran out in a step of amplop's own: mark connected account needs reconnect: ")
	})

	// Access the member removed at Google shows as Gmail refusing the access
	// token amplop still holds, and the action that meets it refuses the
	// conversation as needing a reconnect.
	t.Run("access removed", func(t *testing.T) {
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, blairAccount))
		asked := deployment.Gmail.Requests(http.MethodGet, profilePath)
		before := len(api.Logs())

		refused := applyAction(t, api, member, "archive", inbox["Blair's"].ID)

		assert.Empty(t, refused.Conversations)
		require.Len(t, refused.Refused, 1)
		assert.Equal(t, "needs-reconnect", refused.Refused[0].Reason)
		assert.Equal(t, asked+1, deployment.Gmail.Requests(http.MethodGet, profilePath), "Gmail refused the token")
		assert.Contains(t, api.Logs()[before:], `level=INFO msg="conversation action stopped"`)
		assert.NotContains(t, api.Logs()[before:], "conversation action failed at provider", "only the member can act")
	})

	// Each conversation the action cannot change is refused with its reason,
	// in the order asked: one not the member's or gone from Gmail, one
	// Gmail fails, one whose account needs reconnecting, for which Gmail is
	// not asked. A member with no account gets no places, as an empty list.
	t.Run("refused", func(t *testing.T) {
		require.Equal(t, "needs-reconnect", listAccounts(t, api, member)[1].Status)
		require.NoError(t, alexMail.Users.Threads.Delete("me", "t3").Do())
		unknown := uuid.New()
		ids := []uuid.UUID{unknown, inbox["Gone"].ID, inbox["Fails"].ID, inbox["Blair's"].ID}
		held := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t4/modify")
		asked := deployment.Gmail.Requests(http.MethodGet, profilePath)
		before := len(api.Logs())

		answered := appliedAway(t, api, member, "archive", ids...)
		held.Answer(t, http.StatusBadRequest)
		refused := appliedOf(t, <-answered)
		alone := applyAction(t, api, deployment.Admin(t), "read", unknown)

		assert.Empty(t, refused.Conversations)
		var reasons []string
		for _, r := range refused.Refused {
			reasons = append(reasons, r.ID.String()+" "+r.Reason)
		}
		assert.Equal(t, []string{
			unknown.String() + " not-found",
			ids[1].String() + " not-found",
			ids[2].String() + " failed",
			ids[3].String() + " needs-reconnect",
		}, reasons)
		assert.Equal(t, asked+1, deployment.Gmail.Requests(http.MethodGet, profilePath), "Gmail asked for alex's account alone")
		assert.Contains(t, api.Logs()[before:], `level=INFO msg="conversation action stopped"`, "only the member can act")
		require.NotNil(t, alone.Places)
		assert.Empty(t, *alone.Places)
	})

	// Access removed while an action's changes are at Gmail refuses each
	// conversation Gmail no longer changes as needing a reconnect too, and
	// no other.
	t.Run("access removed during a change", func(t *testing.T) {
		// Given an action on three conversations, each one's change held at
		// Gmail.
		trashed, other, slow := inbox["Trashed"].ID, inbox["Other"].ID, inbox["Slow"].ID
		heldTrashed := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t8/modify")
		heldOther := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t2/modify")
		heldSlow := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t5/modify")
		before := len(api.Logs())
		answered := appliedAway(t, api, member, "archive", trashed, other, slow)
		heldTrashed.Accepted(t)
		heldOther.Accepted(t)
		heldSlow.Accepted(t)

		// When the member removes amplop's access, and Gmail makes the first
		// change and refuses the access token of the other two.
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, accounts[0].ID))
		heldTrashed.Release(t)
		heldOther.Answer(t, http.StatusUnauthorized)
		heldSlow.Answer(t, http.StatusUnauthorized)
		applied := appliedOf(t, <-answered)

		// Then the first is archived, and the two are refused for the
		// account's state, which one line says for both.
		assert.Equal(t, []uuid.UUID{trashed}, idsOf(applied.Conversations))
		var reasons []string
		for _, r := range applied.Refused {
			reasons = append(reasons, r.ID.String()+" "+r.Reason)
		}
		assert.Equal(t, []string{other.String() + " needs-reconnect", slow.String() + " needs-reconnect"}, reasons)
		assert.Equal(t, 1, strings.Count(api.Logs()[before:], `level=INFO msg="conversation action stopped"`))
		assert.NotContains(t, api.Logs()[before:], "conversation action failed at provider")
		listed := conversationsIn(t, api, member, "inbox")
		assert.NotContains(t, listed, "Trashed")
		assert.Contains(t, listed, "Other")
		assert.Contains(t, listed, "Slow")
	})
}

// A late answer from Gmail does not undo a newer change a poll brought
// meanwhile: the action writes at the version read before its calls.
func TestConversationChangeLate(t *testing.T) {
	t.Parallel()

	// Given an action whose call reached Gmail, its reply held.
	seed := changeSeed()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	plans := conversationsIn(t, api, member, "inbox")["Plans"]
	held := deployment.Gmail.Hold(t, http.MethodPost, "/gmail/v1/users/me/threads/t1/modify")
	answered := appliedAway(t, api, member, "read", plans.ID)
	held.Accepted(t)

	// When the member stars the newest message in their own mail app, a
	// poll brings the star, and Gmail's answer arrives, without the star.
	mail := gmailAs(t, deployment, "alex@example.com")
	_, err := mail.Users.Messages.Modify("me", "m2", &gmail.ModifyMessageRequest{AddLabelIds: []string{"STARRED"}}).Do()
	require.NoError(t, err)
	syncNow(t, deployment)
	require.True(t, conversationsIn(t, api, member, "inbox")["Plans"].Starred, "the poll brought the star")
	held.Release(t)
	read := appliedOf(t, <-answered)

	// Then the conversation is read, and keeps the star.
	assert.Empty(t, read.Refused)
	row := conversationsIn(t, api, member, "inbox")["Plans"]
	assert.False(t, row.Unread)
	assert.True(t, row.Starred, "the late answer left the newer star")
}

// without returns labels without label.
func without(labels []string, label string) []string {
	return slices.DeleteFunc(slices.Clone(labels), func(l string) bool { return l == label })
}

// someIDs returns n new conversation IDs as JSON strings, joined by commas.
func someIDs(n int) string {
	ids := make([]string, n)
	for i := range ids {
		ids[i] = `"` + uuid.New().String() + `"`
	}
	return strings.Join(ids, ",")
}
