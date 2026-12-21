package mailjobs

import (
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/provider/google"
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
	assert.Equal(t, []string{searchQueue}, listened(Services{SearchIndex: &fakeSearch{}}))
	assert.Equal(t, []string{searchRebuildQueue}, listened(Services{SearchRebuild: &fakeRebuild{}}))
	assert.Equal(t, []string{searchQueue, searchRebuildQueue},
		listened(Services{SearchIndex: &fakeSearch{}, SearchRebuild: &fakeRebuild{}}))
}
