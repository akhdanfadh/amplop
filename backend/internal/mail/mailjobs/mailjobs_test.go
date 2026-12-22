package mailjobs

import (
	"encoding/json"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// queueWorker launches a worker on url with the jobs' queues and no
// workflows.
func queueWorker(t *testing.T, url string) *dbosutil.Worker {
	t.Helper()

	worker, err := newWorker(url, "worker", Services{}, DefaultWaits(), discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	return worker
}

// A worker takes runs only from the queues whose workflows it runs: without
// Google settings, sends and the Google queue's runs stay queued for a
// worker that has them, whatever other Gmail jobs it was given.
func TestListenedQueues(t *testing.T) {
	url := postgrestest.Migrated(t)
	listened := func(services Services) []string {
		worker, err := newWorker(url, "worker", services, DefaultWaits(), discard)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
		return dbos.ListenedQueues(worker.Context())
	}

	// Only the kit's own queue, which keeps the listen set from being empty.
	assert.Len(t, listened(Services{}), 1)
	gmail, _ := syncServices(t, url)
	// Built only: registering calls none of its methods.
	gmail.OutgoingMessages = outgoingmessage.New(nil, gmail.Accounts, gmailClient(), microtime.Now)
	assert.ElementsMatch(t, []string{googleQueue, googleSendQueue}, listened(gmail))
	assert.Equal(t, []string{contentQueue}, listened(Services{ContentStore: &fakeContent{}}))
	noClient := google.New(google.Settings{}, microtime.Now)
	noGmail := connectedaccount.New(nil, nil, noClient, microtime.Now)
	withoutGmail := listened(Services{Accounts: noGmail, OutgoingMessages: outgoingmessage.New(nil, noGmail, noClient, microtime.Now)})
	assert.NotContains(t, withoutGmail, googleQueue)
	assert.NotContains(t, withoutGmail, googleSendQueue)
	assert.ElementsMatch(t, []string{searchQueue, searchRebuildQueue}, listened(searchServices(t, url, &scriptedIndex{})))
}

// The names and shapes DBOS saves for mail's jobs outlive the code: a run
// an older release saved resumes on this one, which reads them back
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows). The send's
// block holds what a run saved before the send's rework; each other block
// holds what the code gave when the block was written. DBOS saves inputs
// and outputs as JSON unless given another serializer, which amplop is not
// (https://docs.dbos.dev/golang/reference/workflows-steps#serialization).
// A run's own output is here only where something reads it back: the
// rebuild's run reads each member's, and amplop rebuild-search reads the
// rebuild's. The schedules' names are held by TestSchedulesPaused in
// apitests, and the cleanup workflow's by TestCleanupSchedule in dbosutil.
func TestSavedShapes(t *testing.T) {
	encoded := func(value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		return string(raw)
	}
	at := time.Date(2026, 1, 2, 15, 4, 5, 0, time.UTC)
	// id is a message, and a content deletion's blob.
	id := uuid.MustParse("bfd62c98-8013-4f82-b058-bb9a15f96d6d")

	// The queues.
	assert.Equal(t, "amplop.google", googleQueue)
	assert.Equal(t, "amplop.google-send", googleSendQueue)
	assert.Equal(t, "amplop.content", contentQueue)
	assert.Equal(t, "amplop.search", searchQueue)
	assert.Equal(t, "amplop.search-rebuild", searchRebuildQueue)

	// The send. Its input holds an ID and nothing else: no content, no
	// token.
	assert.Equal(t, "amplop.outgoing-message", outgoingMessageWorkflow)
	assert.Equal(t, []string{"prepare send", "send message", "check sent", "give up"},
		[]string{prepareSendStep, sendMessageStep, checkSentStep, giveUpStep})
	assert.Equal(t, "amplop.outgoing-message/bfd62c98-8013-4f82-b058-bb9a15f96d6d", outgoingMessageWorkflowID(id))
	assert.JSONEq(t, `{"MessageID":"bfd62c98-8013-4f82-b058-bb9a15f96d6d"}`, encoded(OutgoingMessageInput{MessageID: id}))
	assert.JSONEq(t, `{"Status":"waiting","HistoryID":"1200"}`,
		encoded(outgoingmessage.Preparation{Status: outgoingmessage.StatusWaiting, HistoryID: "1200"}))
	assert.JSONEq(t, `"sending"`, encoded(outgoingmessage.StatusSending))

	// The account removal. A resumed run reads the outcome back to pick its
	// log level, by this one value. Its input holds an ID and nothing else:
	// no token, no address.
	assert.Equal(t, "amplop.account-removal", accountRemovalWorkflow)
	assert.Equal(t, []string{"revoke token", "discard token"}, []string{revokeTokenStep, discardTokenStep})
	assert.JSONEq(t, `{"RemovalID":5}`, encoded(AccountRemovalInput{RemovalID: 5}))
	assert.JSONEq(t, `"unreadable"`, encoded(connectedaccount.RevokeUnreadable))

	// The sync and its schedule's run.
	assert.Equal(t, "amplop.sync", syncWorkflow)
	assert.Equal(t, "amplop.sync-schedule", syncScheduleWorkflow)
	assert.Equal(t, "sync-7", syncDeduplication(7))
	assert.Equal(t,
		[]string{
			"pick due syncs", "plan", "read changes", "apply changes", "recheck", "poll fail",
			"start", "copy page", "delete earlier", "finish", "wait", "fail",
		},
		[]string{
			pickDueSyncsStep, syncPlanStep, syncReadChangesStep, syncApplyChangesStep, syncRecheckStep, syncPollFailStep,
			syncStartStep, syncCopyPageStep, syncDeleteEarlierStep, syncFinishStep, syncWaitStep, syncFailStep,
		})
	// The input holds an ID and nothing else.
	assert.JSONEq(t, `{"AccountID":7}`, encoded(SyncInput{AccountID: 7}))
	assert.JSONEq(t, `[7,8]`, encoded([]int64{7, 8}))
	assert.JSONEq(t, `{"Value":{"Kind":"poll","Position":"100","RequestedAt":"2026-01-02T15:04:05Z"},"Ending":0,"Failure":""}`,
		encoded(stepResult[mailsync.Plan]{Value: mailsync.Plan{Kind: mailsync.KindPoll, Position: "100", RequestedAt: &at}}))
	assert.JSONEq(t, `"full"`, encoded(mailsync.KindFull))
	assert.JSONEq(t, `{"Fetch":["m1"],"Update":[{"ProviderID":"m2","MailboxProviderIDs":["INBOX"],"Seen":true,"Flagged":false,"Version":9}],"Reread":["m3"],"Deleted":["m4"],"Position":"200","NextPageToken":"p2"}`,
		encoded(mailsync.ChangePage{
			Fetch:  []string{"m1"},
			Update: []mailsync.MessageUpdate{{ProviderID: "m2", MailboxProviderIDs: []string{"INBOX"}, Seen: true, Version: 9}},
			Reread: []string{"m3"}, Deleted: []string{"m4"}, Position: "200", NextPageToken: "p2",
		}))
	assert.JSONEq(t, `{"Again":true,"RequestedAt":null}`, encoded(mailsync.Recheck{Again: true}))
	assert.JSONEq(t, `{"Generation":2,"Since":"2026-01-02T15:04:05Z","Position":"100"}`,
		encoded(mailsync.Run{Generation: 2, Since: at, Position: "100"}))
	// How a step's error ended the sync is saved as a number and a text: a
	// resumed run reads both back.
	assert.Equal(t, []int{1, 2, 3, 4, 5},
		[]int{int(mailsync.EndingRetry), int(mailsync.EndingWait), int(mailsync.EndingGone), int(mailsync.EndingFail), int(mailsync.EndingResync)})
	assert.JSONEq(t, `{"Value":"","Ending":4,"Failure":"token-unreadable"}`,
		encoded(stepResult[string]{Ending: mailsync.EndingFail, Failure: mailsync.FailureTokenUnreadable}))
	assert.Equal(t, []string{"provider", "internal"}, []string{string(mailsync.FailureProvider), string(mailsync.FailureInternal)})

	// The body fetch and its schedule's run.
	assert.Equal(t, "amplop.message-bodies", messageBodiesWorkflow)
	assert.Equal(t, "amplop.message-bodies-schedule", messageBodiesScheduleWorkflow)
	assert.Equal(t, "message-bodies-7", messageBodiesDeduplication(7))
	assert.Equal(t, []string{"fetch bodies", "pick due bodies"}, []string{fetchBodiesStep, pickDueBodiesStep})
	assert.JSONEq(t, `{"AccountID":7}`, encoded(MessageBodiesInput{AccountID: 7}))
	assert.JSONEq(t, `{"Batch":{"Saved":2,"Failed":1,"More":true},"Stopped":false}`,
		encoded(bodyStep{Batch: messagecontent.Batch{Saved: 2, Failed: 1, More: true}}))

	// The two content deletions.
	assert.Equal(t, "amplop.content-deletion", contentDeletionWorkflow)
	assert.Equal(t, "amplop.account-content-deletion", accountContentDeletionWorkflow)
	assert.Equal(t, []string{"delete content", "delete account content"}, []string{deleteContentStep, deleteAccountContentStep})
	assert.JSONEq(t, `{"AccountID":7,"BlobIDs":["bfd62c98-8013-4f82-b058-bb9a15f96d6d"]}`,
		encoded(ContentDeletionInput{AccountID: 7, BlobIDs: []uuid.UUID{id}}))
	assert.JSONEq(t, `{"AccountID":7}`, encoded(AccountContentDeletionInput{AccountID: 7}))

	// The search index's five.
	assert.Equal(t, "amplop.search-indexing", searchIndexingWorkflow)
	assert.Equal(t, "amplop.search-account-removal", searchAccountRemovalWorkflow)
	assert.Equal(t, "amplop.search-rebuild", searchRebuildWorkflow)
	assert.Equal(t, "amplop.search-rebuild-schedule", searchRebuildScheduleWorkflow)
	assert.Equal(t, "amplop.search-member-rebuild", searchMemberRebuildWorkflow)
	assert.Equal(t, []string{"index messages", "remove account", "list owners", "rebuild member"},
		[]string{indexMessagesStep, removeAccountStep, listOwnersStep, rebuildMemberStep})
	// A member's runs share a partition across releases, or two overlap.
	assert.Equal(t, "42", searchPartition(memberid.From(42)))
	assert.JSONEq(t, `{"OwnerUserID":42,"MessageIDs":["bfd62c98-8013-4f82-b058-bb9a15f96d6d"]}`,
		encoded(SearchIndexingInput{OwnerUserID: 42, MessageIDs: []uuid.UUID{id}}))
	assert.JSONEq(t, `{"OwnerUserID":42,"AccountID":7}`, encoded(SearchAccountRemovalInput{OwnerUserID: 42, AccountID: 7}))
	assert.JSONEq(t, `{"OwnerUserID":42}`, encoded(searchMemberRebuildInput{OwnerUserID: 42}))
	assert.JSONEq(t, `{"Messages":3,"Leftovers":1,"Removed":false}`, encoded(search.Rebuilt{Messages: 3, Leftovers: 1}))
	assert.JSONEq(t, `{"Members":2,"Messages":3,"Leftovers":1,"Removed":1}`,
		encoded(SearchRebuildOutput{Members: 2, Messages: 3, Leftovers: 1, Removed: 1}))
}
