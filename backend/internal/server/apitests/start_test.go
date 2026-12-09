package apitests

import (
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// Each role starts without a Google client and leaves Gmail out: an api
// copy offers members no provider, refuses every operation that needs
// Gmail with 409 gmail-not-configured before it reads or saves anything, a
// reconnect of an account that does not exist included, and lands Google's
// redirect on a failure; the worker saves none of Gmail's two schedules,
// so no run asks a Gmail that is not set up. [TestGmail] holds the start
// with a client.
func TestStartWithoutGmail(t *testing.T) {
	t.Parallel()

	// Given an api copy and a worker started without a Google client.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	member := deployment.Member(t)
	// Every schedule a worker may save, but Gmail's.
	var withoutGmail []string
	for name := range workerSchedules {
		if name != syncSchedule && name != messageBodiesSchedule {
			withoutGmail = append(withoutGmail, name)
		}
	}

	// When the member asks for the providers and for each operation that
	// needs Gmail, Google's redirect comes back, and the test reads the
	// schedules saved once the worker started.
	var providers struct{ Data struct{ Offered []string } }
	getJSON(t, member, api.URL.JoinPath("/api/v0/connected-accounts/providers").String(), http.StatusOK, &providers)
	const message = "00000000-0000-0000-0000-000000000000"
	draft := `"to":["blair@example.com"],"cc":[],"bcc":[],"body":"Hi"`
	refused := map[string]string{}
	for path, body := range map[string]string{
		"/api/v0/labels":                                       `{"accountId":1,"name":"Work","parent":null}`,
		"/api/v0/conversations/actions":                        `{"action":"read","ids":["` + message + `"]}`,
		"/api/v0/connected-accounts/google":                    ``,
		"/api/v0/connected-accounts/1/reconnect":               ``,
		"/api/v0/connected-accounts/1/sync":                    ``,
		"/api/v0/outgoing-messages":                            `{"connectedAccountId":1,"subject":"Hi",` + draft + `}`,
		"/api/v0/messages/" + message + "/replies":             `{"connectedAccountId":1,` + draft + `}`,
		"/api/v0/outgoing-messages/" + message + "/send-again": `{"subject":"Hi",` + draft + `}`,
	} {
		request, err := http.NewRequest(http.MethodPost, api.URL.JoinPath(path).String(), strings.NewReader(body))
		require.NoError(t, err)
		if body != "" {
			request.Header.Set("Content-Type", "application/json")
		}
		request.Header.Set("Idempotency-Key", "8d3a3f5e-2a4b-4f5e-9c1d-0b6a7e8f9a10")
		resp, err := member.Do(request)
		require.NoError(t, err)
		answer, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusConflict, resp.StatusCode, "%s answered: %s", path, answer)
		var problem struct{ Type string }
		require.NoError(t, json.Unmarshal(answer, &problem))
		refused[path] = problem.Type
	}
	back := &url.URL{Path: "/api/v0/connected-accounts/google/callback", RawQuery: "state=unused&code=unused"}
	landed := finishConnect(t, api, member, back)
	landedAnonymous := finishConnect(t, api, deployment.Client, back)
	schedules, err := dbos.ListSchedules(deployment.Jobs(t))
	require.NoError(t, err)
	var saved []string
	for _, schedule := range schedules {
		saved = append(saved, schedule.ScheduleName)
	}

	// Then Gmail is offered nowhere, and only Gmail's schedules are missing.
	assert.Empty(t, providers.Data.Offered)
	for path, problem := range refused {
		assert.Equal(t, "/api/v0/problems/gmail-not-configured", problem, path)
	}
	assert.Len(t, refused, 8)
	assert.Equal(t, "failed", landed)
	assert.Equal(t, "failed", landedAnonymous, "asked before the session is looked up")
	assert.NotContains(t, deployment.Logs(), "gmail connect failed", "a missing client is no failure to log")
	assert.ElementsMatch(t, withoutGmail, saved)
}
