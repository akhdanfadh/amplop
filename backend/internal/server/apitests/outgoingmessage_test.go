package apitests

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// A message is saved at the deployment clock's time, which also dates it.
func TestOutgoingMessageCreatedAt(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	deployment.Clock.Advance(30 * time.Minute)
	account := connectGmail(t, deployment, api, member)

	request, err := http.NewRequest(http.MethodPost, api.URL.JoinPath("/api/v0/outgoing-messages").String(), strings.NewReader(
		`{"connectedAccountId":`+strconv.FormatInt(account, 10)+`,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Hello","body":"Hi Blair"}`))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", uuid.New().String())
	resp, err := member.Do(request)
	require.NoError(t, err)
	var created struct{ Data struct{ ID uuid.UUID } }
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&created))
	resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)

	var message struct{ Data struct{ CreatedAt time.Time } }
	getJSON(t, member, api.URL.JoinPath("/api/v0/outgoing-messages", created.Data.ID.String()).String(), http.StatusOK, &message)
	assert.Equal(t, deployment.Clock.Now(), message.Data.CreatedAt)
}
