package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// An account is connected at the deployment clock's time.
func TestConnectedAccountCreatedAt(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	deployment.Clock.Advance(30 * time.Minute)

	connectGmail(t, deployment, api, member)

	var accounts struct {
		Data struct {
			Accounts []struct{ CreatedAt time.Time }
		}
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	require.Len(t, accounts.Data.Accounts, 1)
	assert.Equal(t, deployment.Clock.Now(), accounts.Data.Accounts[0].CreatedAt)
}

// Syncing has not stopped while a run of the sync schedule succeeded
// within the last five minutes of real time, the clock DBOS dates its
// runs by: moving the deployment's clock on does not stop it.
func TestSyncNotStoppedAfterRun(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), scheduleOf(t, "amplop.sync-schedule"))
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	deployment.Clock.Advance(30 * time.Minute)

	var accounts struct{ Data struct{ SyncStopped bool } }
	getJSON(t, deployment.Member(t), api.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	assert.False(t, accounts.Data.SyncStopped)
}
