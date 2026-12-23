package apitests

import (
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/gmail/v1"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
)

// syncTries is how often a sync step calls Gmail before it gives up: once,
// then each retry the deployment's jobs give it.
var syncTries = server.DefaultJobs().Mail.SyncRetries.Attempts + 1

// The page sizes of the Gmail connector's reads, listPageSize and
// historyPageSize in provider/google: a test that seeds one more than a
// page reaches the next page.
const (
	listPage    = 100
	historyPage = 500
)

// syncAnswer is what a test reads of Sync Account Now's answer.
type syncAnswer struct {
	StatusCode int
	// Problem is the problem's type; empty for a success.
	Problem    string
	RetryAfter string
	// SyncStatus is the report's status; empty for a problem.
	SyncStatus string
}

// requestSync asks api, as client, to sync account now, and returns the
// answer.
func requestSync(t testing.TB, api *servertest.Copy, client *http.Client, account int64) syncAnswer {
	t.Helper()
	resp, err := client.Post(api.URL.JoinPath(connectedAccountsPath, strconv.FormatInt(account, 10), "sync").String(), "application/json", nil)
	require.NoError(t, err)
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())

	got := syncAnswer{StatusCode: resp.StatusCode, RetryAfter: resp.Header.Get("Retry-After")}
	if resp.StatusCode == http.StatusAccepted {
		var report struct{ Data struct{ Status string } }
		require.NoError(t, json.Unmarshal(body, &report))
		got.SyncStatus = report.Data.Status
		return got
	}
	var problem struct{ Type string }
	require.NoError(t, json.Unmarshal(body, &problem))
	got.Problem = problem.Type
	return got
}

// syncRuns returns how many runs of the sync workflow the deployment has.
func syncRuns(t testing.TB, deployment *servertest.Deployment) int {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(syncWorkflow), dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	require.NoError(t, err)
	return len(runs)
}

// lastSteps returns the name of each step the deployment's last run of
// workflow recorded, by the step's place in the run, counted from 0.
func lastSteps(t testing.TB, deployment *servertest.Deployment, workflow string) map[int]string {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(workflow), dbos.WithFilterSortDesc(), dbos.WithFilterLimit(1),
		dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	require.NoError(t, err)
	require.Len(t, runs, 1)
	recorded, err := dbos.GetWorkflowSteps(deployment.Jobs(t), runs[0].ID)
	require.NoError(t, err)

	steps := make(map[int]string, len(recorded))
	for _, step := range recorded {
		steps[step.StepID] = step.StepName
	}
	return steps
}

// syncGeneration returns account's stored full sync generation.
func syncGeneration(t testing.TB, deployment *servertest.Deployment, account int64) int {
	t.Helper()
	var generation int
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT sync_generation FROM sync_states WHERE connected_account_id = $1", account).Scan(&generation))
	return generation
}

// messageIDs returns amplop's ID of each of account's stored messages, by
// Gmail's ID.
func messageIDs(t testing.TB, deployment *servertest.Deployment, account int64) map[string]string {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT provider_message_id, id::text FROM messages WHERE connected_account_id = $1", account)
	require.NoError(t, err)
	ids := map[string]string{}
	for rows.Next() {
		var providerID, id string
		require.NoError(t, rows.Scan(&providerID, &id))
		ids[providerID] = id
	}
	require.NoError(t, rows.Err())
	return ids
}

// pageWait bounds the wait for a sync that fetches a whole page: the
// connector paces an account's fetches to about four a second
// (provider/google's fetchUnitsPerMinute), so a page takes about 25
// seconds, past [servertest.Deployment.WaitForJobs]' own bound.
const pageWait = 2 * time.Minute

// waitForSyncEnd waits until account's stored sync status is none of
// passing, then for every job, and returns the status. It fails the test
// if the status does not change within pageWait.
func waitForSyncEnd(t *testing.T, deployment *servertest.Deployment, account int64, passing ...string) string {
	t.Helper()
	var stored string
	require.Eventually(t, func() bool {
		err := deployment.DB.QueryRow(t.Context(), "SELECT status FROM sync_states WHERE connected_account_id = $1", account).Scan(&stored)
		return err == nil && !slices.Contains(passing, stored)
	}, pageWait, 100*time.Millisecond)
	deployment.WaitForJobs(t)
	return stored
}

// messageCount returns how many messages amplop stores for account.
func messageCount(t testing.TB, deployment *servertest.Deployment, account int64) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT count(*) FROM messages WHERE connected_account_id = $1", account).Scan(&count))
	return count
}

// labelPlace returns the place of member's label name, as List Places
// gives it.
func labelPlace(t testing.TB, api *servertest.Copy, member *http.Client, name string) string {
	t.Helper()
	var list struct {
		Data struct {
			Places []struct {
				Place string
				Name  *string
			}
		}
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/places").String(), http.StatusOK, &list)
	for _, place := range list.Data.Places {
		if place.Name != nil && *place.Name == name {
			return place.Place
		}
	}
	require.FailNow(t, "no label "+name)
	return ""
}

// A member starts their account's sync now, at most once per window, and
// only for an account of theirs that needs no reconnect. The subtests run
// in order on one deployment.
func TestSyncNow(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, admin := deployment.Member(t), deployment.Admin(t)

	// The list says syncing stopped until a run of the minute's schedule
	// succeeds, e.g. while no worker runs one.
	t.Run("stopped before any run", func(t *testing.T) {
		var accounts struct{ Data struct{ SyncStopped bool } }

		getJSON(t, member, api.URL.JoinPath(connectedAccountsPath).String(), http.StatusOK, &accounts)

		assert.True(t, accounts.Data.SyncStopped)
	})

	connect := connectedAccountsPath + "/google"
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "alex@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connect, "blair@example.com"))
	deployment.WaitForJobs(t)
	account := listAccounts(t, api, member)[0].ID
	adminAccount := listAccounts(t, api, admin)[0].ID

	t.Run("accepted", func(t *testing.T) {
		runs := syncRuns(t, deployment)

		got := requestSync(t, api, member, account)
		deployment.WaitForJobs(t)

		assert.Equal(t, http.StatusAccepted, got.StatusCode)
		assert.Equal(t, "complete", got.SyncStatus)
		assert.Equal(t, runs+1, syncRuns(t, deployment))
	})

	// A request inside the window after the last is refused with the wait
	// left; one after it is accepted.
	t.Run("throttled", func(t *testing.T) {
		early := mailsync.RequestWindow / 3
		deployment.Clock.Advance(early)

		refused := requestSync(t, api, member, account)
		deployment.Clock.Advance(mailsync.RequestWindow - early)
		accepted := requestSync(t, api, member, account)
		deployment.WaitForJobs(t)

		assert.Equal(t, http.StatusTooManyRequests, refused.StatusCode)
		assert.Equal(t, "/api/v0/problems/sync-throttled", refused.Problem)
		assert.Equal(t, strconv.Itoa(int((mailsync.RequestWindow - early).Seconds())), refused.RetryAfter)
		assert.Equal(t, http.StatusAccepted, accepted.StatusCode)
	})

	t.Run("not the member's", func(t *testing.T) {
		runs := syncRuns(t, deployment)

		another := requestSync(t, api, member, adminAccount)
		missing := requestSync(t, api, member, adminAccount+100)

		for _, got := range []syncAnswer{another, missing} {
			assert.Equal(t, http.StatusNotFound, got.StatusCode)
			assert.Equal(t, "/api/v0/problems/connected-account-not-found", got.Problem)
		}
		assert.Equal(t, runs, syncRuns(t, deployment))
	})

	// An account Google stopped accepting syncs only after a reconnect.
	t.Run("needs reconnect", func(t *testing.T) {
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, account))
		syncNow(t, deployment)
		deployment.Clock.Advance(time.Minute)
		runs := syncRuns(t, deployment)

		got := requestSync(t, api, member, account)

		assert.Equal(t, http.StatusConflict, got.StatusCode)
		assert.Equal(t, "/api/v0/problems/account-needs-reconnect", got.Problem)
		assert.Equal(t, runs, syncRuns(t, deployment))
	})
}

// Syncing has not stopped while a run of the sync schedule succeeded
// within [mailsync.StoppedAfter] of real time, the clock DBOS dates its
// runs by: moving the deployment's clock past it does not stop it.
func TestSyncNotStoppedAfterRun(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	deployment.Clock.Advance(2 * mailsync.StoppedAfter)

	var accounts struct{ Data struct{ SyncStopped bool } }
	getJSON(t, deployment.Member(t), api.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	assert.False(t, accounts.Data.SyncStopped)
}

// A connect's full sync copies the window's mail, Spam and Trash
// included, with Gmail's labels as the account's labels, and leaves out
// mail older than the window. Its run records its steps in the order an
// older release's run resumes by
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
func TestSyncFull(t *testing.T) {
	t.Parallel()

	// Given a mailbox with mail in each kind of place, and one message older
	// than the window.
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users:  []googleemulator.User{{Email: alex, Name: "Alex"}},
		Labels: []googleemulator.Label{{ID: "Label_1", Mailbox: alex, Name: "Work"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Inbox"},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Spam", LabelIDs: []string{"SPAM"}},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "Trash", LabelIDs: []string{"TRASH"}},
			{ID: "m4", Mailbox: alex, From: "blair@example.com", Subject: "Work", LabelIDs: []string{"Label_1"}},
			{
				ID: "m5", Mailbox: alex, From: "blair@example.com", Subject: "Old",
				Received: microtime.Now().Add(-mailsync.Window - 24*time.Hour),
			},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)

	// When the member connects the account.
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)

	// Then each message inside the window is in its place.
	assert.Equal(t, []string{"Inbox"}, conversationSubjects(t, api, member, "inbox"))
	assert.Equal(t, []string{"Spam"}, conversationSubjects(t, api, member, "spam"))
	assert.Equal(t, []string{"Trash"}, conversationSubjects(t, api, member, "trash"))
	assert.Equal(t, []string{"Work"}, conversationSubjects(t, api, member, labelPlace(t, api, member, "Work")))
	assert.ElementsMatch(t, []string{"Inbox", "Work"}, conversationSubjects(t, api, member, "all"))
	// And the run recorded these steps, each in its place, and no other.
	assert.Equal(t, map[int]string{0: "plan", 1: "start", 2: "copy page", 3: "delete earlier", 4: "finish"}, lastSteps(t, deployment, syncWorkflow))
}

// A full sync of a copy holding mail older than the window reaches back to
// it, so a message Gmail still has stays and comes back as Gmail holds it
// now, and one Gmail deleted meanwhile goes, from the search index too. The
// list a search returns comes from storage, so the total alone shows what
// the index holds.
func TestSyncFullReachesBack(t *testing.T) {
	t.Parallel()

	// Given a copy holding two messages that have since aged out of the
	// window.
	const alex = "alex@example.com"
	aging := microtime.Now().Add(-mailsync.Window + 24*time.Hour)
	seed := googleemulator.Seed{
		Users:   []googleemulator.User{{Email: alex, Name: "Alex"}},
		Clients: []googleemulator.Client{mailApp},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Old", Received: aging},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Deleted", Received: aging},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	require.ElementsMatch(t, []string{"Old", "Deleted"}, conversationSubjects(t, api, member, "inbox"))
	deployment.Clock.Advance(2 * 24 * time.Hour)
	require.Equal(t, 1, searchFor(t, api, member, "q=deleted").Total)

	// When the member stars one and deletes the other for good in their
	// own mail app, and a full sync runs again, as after Gmail lost the
	// history.
	mail := gmailAs(t, deployment, alex)
	_, err := mail.Users.Messages.Modify("me", "m1", &gmail.ModifyMessageRequest{AddLabelIds: []string{"STARRED"}}).Do()
	require.NoError(t, err)
	require.NoError(t, mail.Users.Messages.Delete("me", "m2").Do())
	held := deployment.Gmail.Hold(t, http.MethodGet, historyPath)
	require.Equal(t, http.StatusAccepted, requestSync(t, api, member, account).StatusCode)
	held.Answer(t, http.StatusNotFound)
	deployment.WaitForJobs(t)

	// Then the old message is still there, starred, and the deleted one is
	// gone.
	assert.Equal(t, 2, syncGeneration(t, deployment, account))
	assert.Equal(t, []string{"Old"}, conversationSubjects(t, api, member, "inbox"))
	assert.Equal(t, []string{"Old"}, conversationSubjects(t, api, member, "starred"))
	assert.Equal(t, 1, messageCount(t, deployment, account))
	assert.Zero(t, searchFor(t, api, member, "q=deleted").Total)
}

// A full sync copies every page of the window's listing, and leaves out a
// message Gmail received just before the window's start.
func TestSyncFullPages(t *testing.T) {
	t.Parallel()

	// Given one more message than a page in the window, and one received
	// half a second before the window's start once the clock is set.
	const alex = "alex@example.com"
	// Gmail's after: counts whole seconds, so the edge sits 200 ms into a
	// second and the window starts in that same second: Gmail lists the
	// message, and only amplop's own check of the edge leaves it out. The
	// second after the current one keeps the clock moving forward.
	edge := microtime.Now().Truncate(time.Second).Add(time.Second + 200*time.Millisecond - mailsync.Window)
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{
			{ID: "edge", Mailbox: alex, From: "blair@example.com", Subject: "Edge", Received: edge},
		},
	}
	for i := range listPage + 1 {
		seed.Messages = append(seed.Messages, googleemulator.Message{
			ID: fmt.Sprintf("m%03d", i), Mailbox: alex, From: "blair@example.com", Subject: fmt.Sprintf("Message %d", i),
		})
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	deployment.Clock.Advance(edge.Add(mailsync.Window + 500*time.Millisecond).Sub(deployment.Clock.Now()))
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)

	// When the member connects the account.
	account := connectGmail(t, deployment, api, member)
	status := waitForSyncEnd(t, deployment, account, "waiting", "running")

	// Then every message inside the window is copied, from two pages, and
	// the one at the edge is not.
	assert.Equal(t, "complete", status)
	assert.Equal(t, 2, deployment.Gmail.Requests(http.MethodGet, messagesPath), "two pages listed")
	ids := messageIDs(t, deployment, account)
	assert.Len(t, ids, listPage+1)
	assert.NotContains(t, ids, "edge")
}

// A message in a label made in Gmail while a full sync lists the page is
// saved in that label: the sync lists the labels again.
func TestSyncFullNewLabel(t *testing.T) {
	t.Parallel()

	// Given a full sync whose listing of the page reached Gmail, its reply
	// held.
	seed := googleSeed
	seed.Clients = []googleemulator.Client{mailApp}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath)
	connectGmail(t, deployment, api, member)
	held.Accepted(t)

	// When the member makes a label and puts the message in it in their own
	// mail app, and Gmail's reply arrives.
	mail := gmailAs(t, deployment, "alex@example.com")
	label, err := mail.Users.Labels.Create("me", &gmail.Label{Name: "Late"}).Do()
	require.NoError(t, err)
	_, err = mail.Users.Messages.Modify("me", "m1", &gmail.ModifyMessageRequest{AddLabelIds: []string{label.Id}}).Do()
	require.NoError(t, err)
	held.Release(t)
	deployment.WaitForJobs(t)

	// Then the message is in the new label.
	assert.Equal(t, []string{"Hello"}, conversationSubjects(t, api, member, labelPlace(t, api, member, "Late")))
}

// A change made in Gmail by another mail app reaches amplop at the next
// minute's run: a message archived there leaves the inbox here and stays
// in All Mail, one trashed moves to the trash, and a renamed label takes
// its new name. An archived message older than the window stays out of
// the copy. The poll's run, and the schedule's that queued it, record their
// steps in the order an older release's runs resume by
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
func TestSyncPoll(t *testing.T) {
	t.Parallel()

	// Given a connected account whose first full sync is done.
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users:   []googleemulator.User{{Email: alex, Name: "Alex"}},
		Clients: []googleemulator.Client{mailApp},
		Labels:  []googleemulator.Label{{ID: "Label_1", Mailbox: alex, Name: "Work"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Hello"},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Bin"},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "Report", LabelIDs: []string{"INBOX", "Label_1"}},
			{
				ID: "m4", Mailbox: alex, From: "blair@example.com", Subject: "Old",
				Received: microtime.Now().Add(-mailsync.Window - 24*time.Hour),
			},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	require.ElementsMatch(t, []string{"Hello", "Bin", "Report"}, conversationSubjects(t, api, member, "inbox"))

	// When the member archives two messages, trashes one, and renames the
	// label in another mail app, and the minute's schedule runs.
	mail := gmailAs(t, deployment, alex)
	archive := &gmail.ModifyMessageRequest{RemoveLabelIds: []string{"INBOX"}}
	for _, id := range []string{"m1", "m4"} {
		_, err := mail.Users.Messages.Modify("me", id, archive).Do()
		require.NoError(t, err)
	}
	_, err := mail.Users.Messages.Trash("me", "m2").Do()
	require.NoError(t, err)
	_, err = mail.Users.Labels.Patch("me", "Label_1", &gmail.Label{Name: "Projects"}).Do()
	require.NoError(t, err)
	syncNow(t, deployment)

	// Then amplop's copy follows.
	assert.Equal(t, []string{"Report"}, conversationSubjects(t, api, member, "inbox"))
	assert.ElementsMatch(t, []string{"Hello", "Report"}, conversationSubjects(t, api, member, "all"))
	assert.Equal(t, []string{"Bin"}, conversationSubjects(t, api, member, "trash"))
	assert.Equal(t, []string{"Report"}, conversationSubjects(t, api, member, labelPlace(t, api, member, "Projects")))
	// The lists show only the window, so the store is asked.
	assert.NotContains(t, messageIDs(t, deployment, account), "m4")
	// And the run recorded these steps, each in its place, and no other.
	assert.Equal(t, map[int]string{0: "plan", 1: "read changes", 2: "apply changes", 3: "recheck"}, lastSteps(t, deployment, syncWorkflow))
	// The schedule's run picked the account first, then recorded DBOS's own
	// step for queueing its sync, whose name DBOS does not document.
	picked := lastSteps(t, deployment, "amplop.sync-schedule")
	assert.Len(t, picked, 2)
	assert.Equal(t, "pick due syncs", picked[0])
}

// A poll applies every page of the changes Gmail lists, not only the
// first, and a later page's part, which calls Gmail for nothing else,
// takes a token and lists the labels again for a label made since the
// poll's first list.
func TestSyncPollPages(t *testing.T) {
	t.Parallel()

	// Given a connected account whose first full sync is done.
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users:   []googleemulator.User{{Email: alex, Name: "Alex"}},
		Clients: []googleemulator.Client{mailApp},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "First"},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Second"},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)

	// When the member stars and unstars one message in another mail app, a
	// page of history ending unstarred, then stars the other, on the next
	// page. Gmail's records carry a message's labels as they are now, so
	// only a change on the next page shows whether it was read.
	mail := gmailAs(t, deployment, alex)
	for i := range historyPage {
		change := &gmail.ModifyMessageRequest{AddLabelIds: []string{"STARRED"}}
		if i%2 == 1 {
			change = &gmail.ModifyMessageRequest{RemoveLabelIds: []string{"STARRED"}}
		}
		_, err := mail.Users.Messages.Modify("me", "m1", change).Do()
		require.NoError(t, err)
	}
	_, err := mail.Users.Messages.Modify("me", "m2", &gmail.ModifyMessageRequest{AddLabelIds: []string{"STARRED"}}).Do()
	require.NoError(t, err)

	// And when the minute's schedule runs and, while Gmail's reply to the
	// poll's first list of the labels is held, the member makes a label and
	// puts the second message in it.
	held := deployment.Gmail.Hold(t, http.MethodGet, labelsPath)
	_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	held.Accepted(t)
	label, err := mail.Users.Labels.Create("me", &gmail.Label{Name: "Late"}).Do()
	require.NoError(t, err)
	_, err = mail.Users.Messages.Modify("me", "m2", &gmail.ModifyMessageRequest{AddLabelIds: []string{label.Id}}).Do()
	require.NoError(t, err)
	held.Release(t)
	deployment.WaitForJobs(t)

	// Then the second page is applied: its star, and the new label with the
	// message in it.
	assert.Equal(t, []string{"Second"}, conversationSubjects(t, api, member, "starred"))
	assert.Equal(t, []string{"Second"}, conversationSubjects(t, api, member, labelPlace(t, api, member, "Late")))
}

// The minute's probe of a quiet account records its copy as confirmed at
// the time Gmail answered, not when the run began.
func TestSyncQuiet(t *testing.T) {
	t.Parallel()

	// Given a connected account whose first full sync is done.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	deployment.Clock.Advance(time.Minute)

	// When the minute's probe asks Gmail where the account stands, and the
	// answer comes a minute after the run began.
	held := deployment.Gmail.Hold(t, http.MethodGet, profilePath)
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	held.Accepted(t)
	deployment.Clock.Advance(time.Minute)
	answered := deployment.Clock.Now()
	held.Release(t)
	deployment.WaitForJobs(t)

	// Then the account was confirmed then, and no sync ran.
	listed := listAccounts(t, api, member)[0]
	require.NotNil(t, listed.Sync.LastSyncedAt)
	assert.Equal(t, answered, *listed.Sync.LastSyncedAt)
	assert.Equal(t, 1, syncRuns(t, deployment), "connect's full sync alone")
}

// A step that Gmail keeps failing gives up after its tries, and the sync
// records the failure as Gmail's: a full sync ends failed and starts again
// an hour later, and a poll keeps the account complete.
func TestSyncGivesUp(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	gmail := deployment.Gmail

	// Gmail answers each try of the full sync's message list with a 400,
	// which the connector does not retry by itself.
	t.Run("full sync", func(t *testing.T) {
		held := make([]*googleemulator.HeldReply, syncTries)
		for i := range held {
			held[i] = gmail.Hold(t, http.MethodGet, messagesPath)
		}

		connectGmail(t, deployment, api, member)
		for _, reply := range held {
			reply.Answer(t, http.StatusBadRequest)
		}
		deployment.WaitForJobs(t, syncWorkflow)

		listed := listAccounts(t, api, member)[0]
		assert.Equal(t, "failed", listed.Sync.Status)
		require.NotNil(t, listed.Sync.Failure)
		assert.Equal(t, "provider", *listed.Sync.Failure)
	})

	t.Run("again an hour later", func(t *testing.T) {
		deployment.Clock.Advance(mailsync.FailedRetryAfter - time.Minute)
		syncNow(t, deployment)
		before := listAccounts(t, api, member)[0]
		deployment.Clock.Advance(time.Minute)
		syncNow(t, deployment)
		after := listAccounts(t, api, member)[0]

		assert.Equal(t, "failed", before.Sync.Status)
		assert.Equal(t, "complete", after.Sync.Status)
		assert.Nil(t, after.Sync.Failure)
	})

	t.Run("poll", func(t *testing.T) {
		account := listAccounts(t, api, member)[0].ID
		held := make([]*googleemulator.HeldReply, syncTries)
		for i := range held {
			held[i] = gmail.Hold(t, http.MethodGet, historyPath)
		}

		require.Equal(t, http.StatusAccepted, requestSync(t, api, member, account).StatusCode)
		// The Google project's daily quota is used up.
		for _, reply := range held {
			reply.Refuse(t, http.StatusForbidden, "dailyLimitExceeded")
		}
		deployment.WaitForJobs(t, syncWorkflow)

		listed := listAccounts(t, api, member)[0]
		assert.Equal(t, "complete", listed.Sync.Status)
		require.NotNil(t, listed.Sync.Failure)
		assert.Equal(t, "provider", *listed.Sync.Failure)
		assert.Contains(t, deployment.Logs(), "gmail api: 403 dailyLimitExceeded")
	})
}

// A copy in the worker role that crashes during a full sync leaves the run
// for the next copy under its name, which finishes it with every message
// copied, one row each.
func TestSyncWorkerCrash(t *testing.T) {
	t.Parallel()

	// Given a full sync whose fetch of one message reached Gmail, its reply
	// held.
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "One"},
			{ID: "m2", Mailbox: alex, From: "casey@example.com", Subject: "Two"},
			{ID: "m3", Mailbox: alex, From: "drew@example.com", Subject: "Three"},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m2")
	account := connectGmail(t, deployment, api, member)
	held.Accepted(t)

	// When the worker crashes, Gmail's reply arrives while it shuts down,
	// and a new worker starts under its name.
	crashWhileHeld(t, worker, held)
	copiedAfterCrash := messageCount(t, deployment, account)
	deployment.StartCopy(t, workerOptions)
	deployment.WaitForJobs(t)

	// Then the crash left the page unsaved, the copy holds a row for each
	// message now, and the sync is complete.
	assert.Zero(t, copiedAfterCrash, "the page saved Gmail's answer after the crash")
	assert.ElementsMatch(t, []string{"One", "Two", "Three"}, conversationSubjects(t, api, member, "inbox"))
	assert.Equal(t, 3, messageCount(t, deployment, account))
	assert.Equal(t, "complete", listAccounts(t, api, member)[0].Sync.Status)
}

// A poll that Gmail answers 404, for history it no longer keeps, goes on
// to a full sync in the same run, which keeps amplop's ID of every message.
func TestSyncPositionExpired(t *testing.T) {
	t.Parallel()

	// Given a complete account.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	gmail := deployment.Gmail
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", "alex@example.com"))
	deployment.WaitForJobs(t)
	account := listAccounts(t, api, member)[0].ID
	ids := messageIDs(t, deployment, account)
	listed := gmail.Requests(http.MethodGet, messagesPath)
	runs := syncRuns(t, deployment)

	// When its next poll's read of the changes is answered 404.
	held := gmail.Hold(t, http.MethodGet, historyPath)
	require.Equal(t, http.StatusAccepted, requestSync(t, api, member, account).StatusCode)
	held.Answer(t, http.StatusNotFound)
	deployment.WaitForJobs(t)

	// Then the same run copied the window again, as a new generation.
	assert.Equal(t, 2, syncGeneration(t, deployment, account))
	assert.Equal(t, "complete", listAccounts(t, api, member)[0].Sync.Status)
	assert.Equal(t, listed+1, gmail.Requests(http.MethodGet, messagesPath))
	assert.Equal(t, runs+1, syncRuns(t, deployment), "one run polled and copied")
	assert.Equal(t, ids, messageIDs(t, deployment, account))
}

// A member's request that lands while a poll reads Gmail joins that run,
// which polls once more before it ends, so a read of Gmail starts after
// the request.
func TestSyncNowDuringPoll(t *testing.T) {
	t.Parallel()

	// Given a poll that a member's request started after a star in their
	// own mail app, its read of the changes held.
	seed := googleSeed
	seed.Clients = []googleemulator.Client{mailApp}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	emulator := deployment.Gmail
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	runs := syncRuns(t, deployment)
	mail := gmailAs(t, deployment, "alex@example.com")
	_, err := mail.Users.Messages.Modify("me", "m1", &gmail.ModifyMessageRequest{AddLabelIds: []string{"STARRED"}}).Do()
	require.NoError(t, err)
	held := emulator.Hold(t, http.MethodGet, historyPath)
	require.Equal(t, http.StatusAccepted, requestSync(t, api, member, account).StatusCode)
	held.Accepted(t)
	read := emulator.Requests(http.MethodGet, historyPath)

	// When the member archives the message, asks again once the request
	// window passed, and Gmail's answer arrives.
	_, err = mail.Users.Messages.Modify("me", "m1", &gmail.ModifyMessageRequest{RemoveLabelIds: []string{"INBOX"}}).Do()
	require.NoError(t, err)
	deployment.Clock.Advance(time.Minute)
	again := requestSync(t, api, member, account)
	held.Release(t)
	deployment.WaitForJobs(t)

	// Then the running poll read the changes once more, from where its
	// first read ended, and no second run started: both changes are
	// applied.
	assert.Equal(t, http.StatusAccepted, again.StatusCode)
	assert.Equal(t, read+1, emulator.Requests(http.MethodGet, historyPath))
	assert.Equal(t, runs+1, syncRuns(t, deployment))
	assert.Equal(t, []string{"Hello"}, conversationSubjects(t, api, member, "starred"))
	assert.Empty(t, conversationSubjects(t, api, member, "inbox"))
}

// A copy in the worker role that crashes during a poll leaves the run for
// the next copy under its name, which applies the parts it had not
// reached of the page the first copy read, without reading Gmail's changes
// again.
func TestSyncWorkerCrashDuringPoll(t *testing.T) {
	t.Parallel()

	// Given a poll of a page of two parts, a star and a new message, whose
	// fetch of the new message, in the second part, reached Gmail, its
	// reply held.
	seed := googleSeed
	seed.Clients = []googleemulator.Client{mailApp}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	mail := gmailAs(t, deployment, "alex@example.com")
	_, err := mail.Users.Messages.Modify("me", "m1", &gmail.ModifyMessageRequest{AddLabelIds: []string{"STARRED"}}).Do()
	require.NoError(t, err)
	raw := base64.URLEncoding.EncodeToString([]byte("From: alex@example.com\r\nTo: alex@example.com\r\nSubject: New\r\n\r\nHi.\r\n"))
	sent, err := mail.Users.Messages.Send("me", &gmail.Message{Raw: raw}).Do()
	require.NoError(t, err)
	held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/"+sent.Id)
	_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	held.Accepted(t)
	read := deployment.Gmail.Requests(http.MethodGet, historyPath)

	// When the worker crashes, Gmail's reply arrives while it shuts down,
	// and a new worker starts under its name.
	crashWhileHeld(t, worker, held)
	sentAfterCrash := conversationSubjects(t, api, member, "sent")
	deployment.StartCopy(t, workerOptions)
	deployment.WaitForJobs(t)

	// Then the crash left the new message unsaved, and both changes are
	// applied now, from the one read of the changes.
	assert.NotContains(t, sentAfterCrash, "New", "the part saved Gmail's answer after the crash")
	assert.Equal(t, []string{"Hello"}, conversationSubjects(t, api, member, "starred"))
	assert.Contains(t, conversationSubjects(t, api, member, "sent"), "New")
	assert.Equal(t, read, deployment.Gmail.Requests(http.MethodGet, historyPath))
}

// The minute's schedule starts no second sync of an account whose sync
// still runs: it finds the running one.
func TestSyncScheduleOnePerAccount(t *testing.T) {
	t.Parallel()

	// Given a connect's full sync whose listing reached Gmail, its reply
	// held.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath)
	connectGmail(t, deployment, api, member)
	held.Accepted(t)

	// When the minute's schedule runs, and Gmail's reply arrives.
	run, err := dbos.TriggerSchedule[int](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	_, err = run.GetResult(dbos.WithHandleTimeout(10 * time.Second))
	require.NoError(t, err)
	held.Release(t)
	deployment.WaitForJobs(t)

	// Then the account had one sync run.
	assert.Equal(t, 1, syncRuns(t, deployment))
}
