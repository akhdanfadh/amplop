package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// Every deployment's clock starts at the program's start time, in UTC,
// with digits below the millisecond; the template signed its users in a
// minute before, by its own clock. Every copy counts by the deployment's
// clock: past a session's 30-day lifetime, the session ends on each, here
// the member's on one copy and the administrator's on the other, as a copy
// that finds a session ended deletes it.
func TestClock(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	other := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	second := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	start := deployment.Clock.Now()
	var sessions struct {
		Data struct {
			Sessions []struct {
				SignedInAt time.Time `json:"signedInAt"`
			}
		}
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/sessions").String(), http.StatusOK, &sessions)

	deployment.Clock.Advance(31 * 24 * time.Hour)
	ended := map[string]int{}
	asked := map[string]struct {
		copy   *servertest.Copy
		client *http.Client
	}{"first copy": {api, member}, "second copy": {second, admin}}
	for name, a := range asked {
		resp, err := a.client.Get(a.copy.URL.JoinPath("/api/v0/sessions/current").String())
		require.NoError(t, err)
		ended[name] = readAnswer(t, resp).StatusCode
	}

	assert.Equal(t, start, other.Clock.Now())
	assert.Equal(t, time.UTC, start.Location())
	assert.NotEqual(t, start.Truncate(time.Millisecond), start, "the start has digits below the millisecond")
	require.Len(t, sessions.Data.Sessions, 1)
	assert.True(t, start.Add(-time.Minute).Equal(sessions.Data.Sessions[0].SignedInAt), "signed in at %v", sessions.Data.Sessions[0].SignedInAt)
	assert.Equal(t, map[string]int{"first copy": http.StatusUnauthorized, "second copy": http.StatusUnauthorized}, ended)
}

// A deployment set up empty has no accounts, and a copy's settings over
// the kit's reach it: with a setup token, setup is open.
func TestEmpty(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	api := deployment.StartCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_SETUP_TOKEN": "a-setup-token-of-at-least-32-characters"}})
	var setup struct{ Data struct{ Status string } }

	getJSON(t, deployment.Client, api.URL.JoinPath("/api/v0/setup").String(), http.StatusOK, &setup)

	assert.Equal(t, "open", setup.Data.Status)
}

// With Gmail, every copy is set up for the test's Google emulator: a
// member connects an account through its consent page, and a worker
// synchronizes the account's mail.
func TestGmail(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)

	assert.Equal(t, []string{"Hello"}, conversationSubjects(t, api, member, "inbox"))
}
