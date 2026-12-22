package apitests

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
)

// accountChange sends method, with body as JSON when not empty, to
// account's path on api as client, and returns the answer and its decoded
// body.
func accountChange(t *testing.T, api *servertest.Copy, client *http.Client, method string, account int64, body string) (answer, map[string]any) {
	t.Helper()
	request, err := http.NewRequest(method, api.URL.JoinPath(connectedAccountsPath, strconv.FormatInt(account, 10)).String(), strings.NewReader(body))
	require.NoError(t, err)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	resp, err := client.Do(request)
	require.NoError(t, err)
	var decoded map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&decoded))
	return readAnswer(t, resp), decoded
}

// A member renames and disconnects only their own accounts; a disconnect
// ends amplop's permission at Google unless another member connected the
// same Google account. The subtests run in order on one deployment.
func TestConnectedAccountChange(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, admin := deployment.Member(t), deployment.Admin(t)
	connect := connectedAccountsPath + "/google"
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "alex@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "blair@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connect, "alex@example.com"))
	deployment.WaitForJobs(t)
	listed := listAccounts(t, api, member)
	alex, blair := listed[0].ID, listed[1].ID

	t.Run("renamed", func(t *testing.T) {
		renamed, body := accountChange(t, api, member, http.MethodPatch, alex, `{"name":"  Studio  "}`)
		named := listAccounts(t, api, member)[0].Name
		cleared, _ := accountChange(t, api, member, http.MethodPatch, alex, `{"name":" "}`)

		assert.Equal(t, http.StatusOK, renamed.StatusCode)
		assert.Equal(t, "Studio", body["data"].(map[string]any)["account"].(map[string]any)["name"])
		require.NotNil(t, named)
		assert.Equal(t, "Studio", *named)
		assert.Equal(t, http.StatusOK, cleared.StatusCode)
		assert.Nil(t, listAccounts(t, api, member)[0].Name)
	})

	// A name longer than the limit, or one with a line break, is refused
	// on the name field.
	t.Run("name refused", func(t *testing.T) {
		for _, name := range []string{strings.Repeat("a", 65), `Stu\ndio`} {
			refused, body := accountChange(t, api, member, http.MethodPatch, alex, `{"name":"`+name+`"}`)

			assert.Equal(t, http.StatusUnprocessableEntity, refused.StatusCode, name)
			errors, _ := body["errors"].([]any)
			require.Len(t, errors, 1, name)
			assert.Equal(t, "body.name", errors[0].(map[string]any)["location"], name)
		}
	})

	// Another member's account is answered as a missing one, and is left
	// as it was.
	t.Run("other member's account", func(t *testing.T) {
		renamed, renameBody := accountChange(t, api, admin, http.MethodPatch, alex, `{"name":"Mine"}`)
		deleted, deleteBody := accountChange(t, api, admin, http.MethodDelete, alex, "")

		for _, got := range []struct {
			answer answer
			body   map[string]any
		}{{renamed, renameBody}, {deleted, deleteBody}} {
			assert.Equal(t, http.StatusNotFound, got.answer.StatusCode)
			assert.Equal(t, "/api/v0/problems/connected-account-not-found", got.body["type"])
		}
		assert.Len(t, listAccounts(t, api, member), 2)
		assert.Nil(t, listAccounts(t, api, member)[0].Name)
	})

	// The administrator's connection of alex shares the grant at Google,
	// so the member's disconnect leaves it alone.
	t.Run("disconnected, shared", func(t *testing.T) {
		disconnected, body := accountChange(t, api, member, http.MethodDelete, alex, "")
		deployment.WaitForJobs(t)

		assert.Equal(t, http.StatusOK, disconnected.StatusCode)
		assert.Equal(t, "alex@example.com", body["data"].(map[string]any)["account"].(map[string]any)["email"])
		assert.Len(t, listAccounts(t, api, member), 1)
		assert.Zero(t, deployment.Gmail.Requests(http.MethodPost, revokePath))
	})

	t.Run("disconnected", func(t *testing.T) {
		disconnected, _ := accountChange(t, api, member, http.MethodDelete, blair, "")
		deployment.WaitForJobs(t)

		assert.Equal(t, http.StatusOK, disconnected.StatusCode)
		assert.Empty(t, listAccounts(t, api, member))
		assert.Equal(t, 1, deployment.Gmail.Requests(http.MethodPost, revokePath))
	})

	// A revoke Google never answers is tried 6 times, the first and 5
	// retries; then the removal is discarded, so no sealed token is kept,
	// and the run fails. It records its two steps in the order an older
	// release's run resumes by
	// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
	t.Run("revoke gave up", func(t *testing.T) {
		require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "blair@example.com"))
		deployment.WaitForJobs(t)
		account := listAccounts(t, api, member)[0].ID
		var held []*googleemulator.HeldReply
		for range 6 {
			held = append(held, deployment.Gmail.Hold(t, http.MethodPost, revokePath))
		}

		disconnected, _ := accountChange(t, api, member, http.MethodDelete, account, "")
		for _, reply := range held {
			reply.Drop(t)
		}
		deployment.WaitForJobs(t, accountRemovalWorkflow)

		assert.Equal(t, http.StatusOK, disconnected.StatusCode)
		var removals int
		require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM account_removals").Scan(&removals))
		assert.Zero(t, removals)
		assert.Equal(t, 1+6, deployment.Gmail.Requests(http.MethodPost, revokePath))
		assert.Equal(t, map[int]string{0: "revoke token", 1: "discard token"}, lastSteps(t, deployment, accountRemovalWorkflow))
	})
}
