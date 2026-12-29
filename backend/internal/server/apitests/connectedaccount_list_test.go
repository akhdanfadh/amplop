package apitests

import (
	"io"
	"net/http"
	"strconv"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// A member sees their own accounts, oldest first, each with whether amplop
// can use it and what they may ask of it now, and never Google's ID for
// it. The subtests run in order on one deployment.
func TestConnectedAccountList(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, admin := deployment.Member(t), deployment.Admin(t)
	connect := connectedAccountsPath + "/google"
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connect, "alex@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "alex@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "blair@example.com"))
	deployment.WaitForJobs(t)

	t.Run("own accounts", func(t *testing.T) {
		resp, err := member.Get(api.URL.JoinPath(connectedAccountsPath).String())
		require.NoError(t, err)
		body, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())

		listed := listAccounts(t, api, member)
		require.Len(t, listed, 2)
		assert.Equal(t, []string{"alex@example.com", "blair@example.com"}, []string{listed[0].Email, listed[1].Email})
		for _, account := range listed {
			assert.Equal(t, "usable", account.Status)
			assert.Contains(t, account.AllowedActions, "send", "a usable account sends")
			assert.Equal(t, "complete", account.Sync.Status, "connect's full sync")
			require.NotNil(t, account.Sync.LastSyncedAt)
			assert.Equal(t, deployment.Clock.Now(), *account.Sync.LastSyncedAt)
		}
		assert.NotContains(t, string(body), alexSubject)
		assert.NotContains(t, string(body), blairSubject)
	})

	t.Run("providers", func(t *testing.T) {
		var providers struct{ Data struct{ Offered []string } }

		getJSON(t, member, api.URL.JoinPath(connectedAccountsPath, "providers").String(), http.StatusOK, &providers)

		assert.Equal(t, []string{"gmail"}, providers.Data.Offered)
	})

	// A token no configured key opens, e.g. after a key was lost, shows as
	// unreadable, syncs without marking the account as needing a
	// reconnect, and is dropped by the disconnect's job without reaching
	// Google.
	t.Run("token unreadable", func(t *testing.T) {
		blair := listAccounts(t, api, member)[1].ID
		_, err := deployment.DB.Exec(t.Context(), "UPDATE connected_accounts SET refresh_token_key_id = 'lost' WHERE id = $1", blair)
		require.NoError(t, err)

		listed := listAccounts(t, api, member)[1]
		_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
		require.NoError(t, err)
		// The sync fails on the token, as its report then says.
		deployment.WaitForJobs(t, syncWorkflow)
		synced := listAccounts(t, api, member)[1]
		revokes := deployment.Gmail.Requests(http.MethodPost, revokePath)
		request, err := http.NewRequest(http.MethodDelete, api.URL.JoinPath(connectedAccountsPath, strconv.FormatInt(blair, 10)).String(), nil)
		require.NoError(t, err)
		resp, err := member.Do(request)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, readAnswer(t, resp).StatusCode)
		deployment.WaitForJobs(t)

		assert.Equal(t, "token-unreadable", listed.Status)
		assert.NotContains(t, listed.AllowedActions, "send", "an unreadable token sends nothing")
		assert.Equal(t, "token-unreadable", synced.Status)
		assert.Nil(t, synced.NeedsReconnectSince)
		assert.Equal(t, revokes, deployment.Gmail.Requests(http.MethodPost, revokePath))
		assert.Contains(t, api.Logs(), "outcome=unreadable", "the job judges the token, not the disconnect")
	})
}
