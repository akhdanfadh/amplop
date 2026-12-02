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

// An account is connected at the server clock's time.
func TestConnectedAccountCreatedAt(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{Gmail: &googleSeed})
	member := app.Member(t)
	app.Clock.Advance(30 * time.Minute)

	connectGmail(t, app, member)

	var accounts struct {
		Data struct {
			Accounts []struct{ CreatedAt time.Time }
		}
	}
	getJSON(t, member, app.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	require.Len(t, accounts.Data.Accounts, 1)
	assert.Equal(t, app.Clock.Now(), accounts.Data.Accounts[0].CreatedAt)
}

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
