package apitests

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"google.golang.org/api/gmail/v1"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
)

const (
	// messageBodiesWorkflow is the background body fetch's workflow, by the
	// name DBOS keeps.
	messageBodiesWorkflow = "amplop.message-bodies"
	// unusedContentCleanup is the schedule of the sweep of content no part
	// names.
	unusedContentCleanup = "amplop.cleanup.unused-message-content"
)

// fire runs schedule once, and waits until its own run ends, which is after
// it asked for every run it starts.
func fire(t testing.TB, deployment *servertest.Deployment, schedule string) {
	t.Helper()
	run, err := dbos.TriggerSchedule[any](deployment.Jobs(t), schedule)
	require.NoError(t, err)
	_, err = run.GetResult(dbos.WithHandleTimeout(10 * time.Second))
	require.NoError(t, err)
}

// bodyRuns returns the status of each body fetch run, oldest first.
func bodyRuns(t testing.TB, deployment *servertest.Deployment) []dbos.WorkflowStatusType {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(messageBodiesWorkflow))
	require.NoError(t, err)
	statuses := []dbos.WorkflowStatusType{}
	for _, run := range runs {
		statuses = append(statuses, run.Status)
	}
	return statuses
}

// The minute's schedule fetches the bodies that are due, one run an
// account. The subtests run in order on one deployment, each on what the
// one before left; the later ones move the clock, and the last revokes the
// account's access.
func TestMessageBodies(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	now := microtime.Now()
	// The newest is fetched first.
	seed := googleemulator.Seed{
		Users:   []googleemulator.User{{Email: alex, Name: "Alex"}},
		Clients: []googleemulator.Client{mailApp},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Deleted", Body: "one", Received: now.Add(-time.Hour)},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Refused", Body: "two", Received: now.Add(-2 * time.Hour)},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "Saved", Body: "three", Received: now.Add(-3 * time.Hour)},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	mail := gmailAs(t, deployment, alex)
	ids := messageIDs(t, deployment, account)
	asked := func(message string) int {
		return deployment.Gmail.Requests(http.MethodGet, messagesPath+"/"+message)
	}

	// One run takes the account's bodies: a second minute starts none
	// beside it, a message deleted between its listing and its save is
	// passed over, one Gmail no longer has is marked, and the rest is saved.
	// It and the schedule's run record their steps in the order an older
	// release's runs resume by
	// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
	t.Run("one run", func(t *testing.T) {
		deleted := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
		refused := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m2")
		fire(t, deployment, messageBodiesSchedule)
		deleted.Accepted(t)
		fire(t, deployment, messageBodiesSchedule)

		require.NoError(t, mail.Users.Messages.Delete("me", "m1").Do())
		_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
		require.NoError(t, err)
		require.Eventually(t, func() bool { return messageCount(t, deployment, account) == 2 }, 10*time.Second, 20*time.Millisecond, "the sync deletes the message")
		deleted.Release(t)
		refused.Answer(t, http.StatusNotFound)
		deployment.WaitForJobs(t)

		assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusSuccess}, bodyRuns(t, deployment))
		assert.Contains(t, deployment.Logs(), `msg="message body fetch failed" account_id=`)
		assert.Contains(t, deployment.Logs(), "message_id="+ids["m2"])
		assert.Zero(t, partRows(t, deployment, ids["m1"]))
		assert.Zero(t, partRows(t, deployment, ids["m2"]))
		assert.Equal(t, 1, partRows(t, deployment, ids["m3"]))
		assert.Equal(t, map[int]string{0: "fetch bodies"}, lastSteps(t, deployment, messageBodiesWorkflow))
		// The schedule's run picked the account first, then recorded DBOS's
		// own step for queueing its fetch, whose name DBOS does not document.
		picked := lastSteps(t, deployment, "amplop.message-bodies-schedule")
		assert.Len(t, picked, 2)
		assert.Equal(t, "pick due bodies", picked[0])
	})

	// A message whose fetch failed for good is asked for again a day later,
	// not before.
	t.Run("a day later", func(t *testing.T) {
		before := asked("m2")
		deployment.Clock.Advance(23 * time.Hour)
		fire(t, deployment, messageBodiesSchedule)
		deployment.WaitForJobs(t)
		soon := asked("m2")
		deployment.Clock.Advance(2 * time.Hour)

		// Any other refusal, here of the account, ends the run in error.
		held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m2")
		fire(t, deployment, messageBodiesSchedule)
		held.Answer(t, http.StatusForbidden)
		deployment.WaitForJobs(t, messageBodiesWorkflow)

		assert.Equal(t, before, soon)
		assert.Equal(t, before+1, asked("m2"))
		assert.Zero(t, partRows(t, deployment, ids["m2"]))
		assert.Equal(t, []dbos.WorkflowStatusType{dbos.WorkflowStatusSuccess, dbos.WorkflowStatusError}, bodyRuns(t, deployment))
	})

	// The next minute carries on where a failed run stopped.
	t.Run("after a failure", func(t *testing.T) {
		fire(t, deployment, messageBodiesSchedule)
		deployment.WaitForJobs(t)

		assert.Equal(t, 1, partRows(t, deployment, ids["m2"]))
	})

	// An account whose access was revoked ends the run without an error;
	// the account's status says why.
	t.Run("revoked", func(t *testing.T) {
		raw := base64.URLEncoding.EncodeToString([]byte("From: alex@example.com\r\nTo: alex@example.com\r\nSubject: New\r\n\r\nfour\r\n"))
		_, err := mail.Users.Messages.Send("me", &gmail.Message{Raw: raw}).Do()
		require.NoError(t, err)
		syncNow(t, deployment)
		require.Equal(t, 3, messageCount(t, deployment, account))
		// Past the access token's hour, so the run asks Google for another.
		deployment.Clock.Advance(2 * time.Hour)
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, account))

		fire(t, deployment, messageBodiesSchedule)
		deployment.WaitForJobs(t)

		runs := bodyRuns(t, deployment)
		require.Len(t, runs, 4)
		assert.Equal(t, dbos.WorkflowStatusSuccess, runs[3])
		assert.Equal(t, "needs-reconnect", listAccounts(t, api, member)[0].Status)
	})
}

// The sweep deletes content that no part names once it is a day old, e.g.
// what a save left behind that failed after it stored the content, and
// keeps what a part names.
func TestUnusedContentCleanup(t *testing.T) {
	t.Parallel()

	// Given a message whose content is stored, and content no part names.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	id := messageIDs(t, deployment, account)["m1"]
	readContent(t, api, member, id)
	store := contentStore(t, deployment, api)
	named := messagecontent.Ref{Account: account, ID: blobOf(t, deployment, id, "text", "text/html")}
	orphan := messagecontent.Ref{Account: account, ID: uuid.New()}
	require.NoError(t, store.Put(t.Context(), orphan, strings.NewReader("left behind")))
	stored := func(ref messagecontent.Ref) bool {
		content, err := store.Get(t.Context(), ref)
		if err != nil {
			require.ErrorIs(t, err, messagecontent.ErrNotStored)
			return false
		}
		require.NoError(t, content.Close())
		return true
	}

	// When the sweep runs within the day, and after it.
	deployment.Clock.Advance(23 * time.Hour)
	fire(t, deployment, unusedContentCleanup)
	young := stored(orphan)
	deployment.Clock.Advance(2 * time.Hour)
	fire(t, deployment, unusedContentCleanup)

	// Then only the second deleted the unnamed content.
	assert.True(t, young, "a save may still be about to name it")
	assert.False(t, stored(orphan))
	assert.True(t, stored(named))
}
