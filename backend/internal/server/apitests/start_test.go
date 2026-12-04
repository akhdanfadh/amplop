package apitests

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	amplopdbos "amplop/internal/dbos"
	"amplop/internal/server/servertest"
)

// Each role starts without a Google client and leaves Gmail out: serve
// offers members no provider and refuses a label change and a
// conversation action with 409 gmail-not-configured, and the worker
// deletes Gmail's two schedules, so no run asks a Gmail that is not set
// up. [TestGmail] holds the start with a client.
func TestStartWithoutGmail(t *testing.T) {
	t.Parallel()

	// Given a server and a worker started without a Google client.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	member := deployment.Member(t)
	// Every schedule a worker may save, but Gmail's.
	var withoutGmail []string
	for _, schedule := range amplopdbos.Schedules() {
		if schedule.WorkflowName != "amplop.sync-schedule" && schedule.WorkflowName != "amplop.message-bodies-schedule" {
			withoutGmail = append(withoutGmail, schedule.ScheduleName)
		}
	}

	// When the member asks for the providers, changes a label, and acts on
	// a conversation, and the test reads the schedules left once the worker
	// started; the kit saves every schedule, paused, before it starts one.
	var providers struct{ Data struct{ Offered []string } }
	getJSON(t, member, api.URL.JoinPath("/api/v0/connected-accounts/providers").String(), http.StatusOK, &providers)
	refused := map[string]string{}
	for path, body := range map[string]string{
		"/api/v0/labels":                `{"accountId":1,"name":"Work","parent":null}`,
		"/api/v0/conversations/actions": `{"action":"read","ids":["00000000-0000-0000-0000-000000000000"]}`,
	} {
		resp, err := member.Post(api.URL.JoinPath(path).String(), "application/json", strings.NewReader(body))
		require.NoError(t, err)
		answer, err := io.ReadAll(resp.Body)
		require.NoError(t, err)
		require.NoError(t, resp.Body.Close())
		require.Equal(t, http.StatusConflict, resp.StatusCode, "%s answered: %s", path, answer)
		var problem struct{ Type string }
		require.NoError(t, json.Unmarshal(answer, &problem))
		refused[path] = problem.Type
	}
	schedules, err := dbos.ListSchedules(deployment.Jobs(t))
	require.NoError(t, err)
	var saved []string
	for _, schedule := range schedules {
		saved = append(saved, schedule.ScheduleName)
	}

	// Then Gmail is offered nowhere, and only Gmail's schedules are gone.
	assert.Empty(t, providers.Data.Offered)
	assert.Equal(t, map[string]string{
		"/api/v0/labels":                "/api/v0/problems/gmail-not-configured",
		"/api/v0/conversations/actions": "/api/v0/problems/gmail-not-configured",
	}, refused)
	assert.ElementsMatch(t, withoutGmail, saved)
}
