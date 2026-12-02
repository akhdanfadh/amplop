package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/servertest"
)

// Syncing has not stopped while a run of the sync schedule succeeded
// within the last five minutes of real time, the clock DBOS dates its
// runs by: moving the server's clock on does not stop it.
func TestSyncNotStoppedAfterRun(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{Gmail: &googleSeed})
	app.StartWorker(t)
	_, err := dbos.TriggerSchedule[any](app.Jobs(t), scheduleOf(t, "amplop.sync-schedule"))
	require.NoError(t, err)
	app.WaitForJobs(t)

	app.Clock.Advance(30 * time.Minute)

	var accounts struct{ Data struct{ SyncStopped bool } }
	getJSON(t, app.Member(t), app.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	assert.False(t, accounts.Data.SyncStopped)
}
