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

// A copy started without a Google client leaves Gmail out: its API offers
// members no provider, refuses every operation that needs Gmail with 409
// gmail-not-configured before it reads or saves anything, a reconnect of
// an account that does not exist included, refuses a change of
// conversations wrong in itself with 422 first, still answers a list of
// conversations and looks a message up, and lands Google's redirect on a
// failure; its jobs save none of Gmail's two schedules, so no run asks a
// Gmail that is not set up. [TestGmail] holds the start with a client.
func TestStartWithoutGmail(t *testing.T) {
	t.Parallel()

	// Given a copy started without a Google client.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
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
	// schedules saved once the copy started.
	var providers struct{ Data struct{ Offered []string } }
	getJSON(t, member, api.URL.JoinPath("/api/v0/connected-accounts/providers").String(), http.StatusOK, &providers)
	const message = "00000000-0000-0000-0000-000000000000"
	draft := `"to":["blair@example.com"],"cc":[],"bcc":[],"body":"Hi"`
	refused := map[string]string{}
	for _, c := range []struct{ method, path, body string }{
		// A name of one no-break space, U+00A0, is blank to the label
		// service but not to the schema: the missing client is told first.
		{http.MethodPost, "/api/v0/labels", `{"accountId":1,"name":"\u00a0","parent":null}`},
		{http.MethodPatch, "/api/v0/labels/" + message, `{"name":"Work","parent":null}`},
		{http.MethodDelete, "/api/v0/labels/" + message, ``},
		{http.MethodPost, "/api/v0/conversations/actions", `{"action":"read","ids":["` + message + `"]}`},
		{http.MethodPost, "/api/v0/conversations/changes", `{"changes":[{"ids":["` + message + `"],"add":["inbox"]}]}`},
		{http.MethodPost, "/api/v0/connected-accounts/google", ``},
		{http.MethodPost, "/api/v0/connected-accounts/1/reconnect", ``},
		{http.MethodPost, "/api/v0/connected-accounts/1/sync", ``},
		// No recipient: the schema takes it, the send's own check would
		// refuse it. The missing client is told first.
		{http.MethodPost, "/api/v0/outgoing-messages", `{"connectedAccountId":1,"to":[],"cc":[],"bcc":[],"subject":"Hi","body":"Hi"}`},
		{http.MethodPost, "/api/v0/messages/" + message + "/replies", `{"connectedAccountId":1,` + draft + `}`},
		{http.MethodPost, "/api/v0/outgoing-messages/" + message + "/send-again", `{"subject":"Hi",` + draft + `}`},
	} {
		path, body := c.method+" "+c.path, c.body
		request, err := http.NewRequest(c.method, api.URL.JoinPath(c.path).String(), strings.NewReader(body))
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
	// A change the schema refuses, then one only its own checks refuse,
	// answer 422 before the missing client: they are wrong wherever sent.
	invalid := map[string]string{}
	for location, body := range map[string]string{
		"body.changes[0].ids": `{"changes":[{"ids":[],"add":["inbox"]}]}`,
		"body.changes[0]":     `{"changes":[{"ids":["` + message + `"],"add":["inbox"],"remove":["inbox"]}]}`,
	} {
		status, raw := sendJSON(t, member, http.MethodPost, api.URL.JoinPath("/api/v0/conversations/changes").String(), body)
		require.Equal(t, http.StatusUnprocessableEntity, status, string(raw))
		_, invalid[location] = problemOf(t, raw)
	}
	var inbox struct {
		Data struct{ Conversations []struct{ ID string } }
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/conversations").String()+"?place=inbox", http.StatusOK, &inbox)
	// Reading a message asks for Gmail only once it has to fetch one the
	// member has.
	unknown, raw := sendJSON(t, member, http.MethodGet, api.URL.JoinPath(messagePath(message, "content")).String(), "")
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
	assert.Len(t, refused, 11)
	assert.Empty(t, inbox.Data.Conversations)
	require.Equal(t, http.StatusNotFound, unknown, string(raw))
	missing, _ := problemOf(t, raw)
	assert.Equal(t, "/api/v0/problems/message-not-found", missing)
	for location, got := range invalid {
		assert.Equal(t, location, got)
	}
	assert.Equal(t, "failed", landed)
	assert.Equal(t, "failed", landedAnonymous, "asked before the session is looked up")
	assert.NotContains(t, deployment.Logs(), "gmail connect failed", "a missing client is no failure to log")
	assert.ElementsMatch(t, withoutGmail, saved)
}
