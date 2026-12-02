package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/servertest"
)

// Every test's clock starts at the program's start time, cut to the second,
// in UTC; the template signed its users in a minute before, by its own
// clock. The server counts by the test's clock: past a session's 30-day
// lifetime, the session ends.
func TestClock(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{})
	other := servertest.Start(t, servertest.Options{})
	start := app.Clock.Now()
	var sessions struct {
		Data struct {
			Sessions []struct {
				SignedInAt time.Time `json:"signedInAt"`
			}
		}
	}
	getJSON(t, app.Member(t), app.URL.JoinPath("/api/v0/sessions").String(), http.StatusOK, &sessions)

	app.Clock.Advance(31 * 24 * time.Hour)
	resp, err := app.Member(t).Get(app.URL.JoinPath("/api/v0/sessions/current").String())
	require.NoError(t, err)
	resp.Body.Close()

	assert.Equal(t, start, other.Clock.Now())
	assert.Equal(t, time.UTC, start.Location())
	assert.Equal(t, start.Truncate(time.Second), start)
	require.Len(t, sessions.Data.Sessions, 1)
	assert.True(t, start.Add(-time.Minute).Equal(sessions.Data.Sessions[0].SignedInAt), "signed in at %v", sessions.Data.Sessions[0].SignedInAt)
	assert.Equal(t, http.StatusUnauthorized, resp.StatusCode)
}

// An app started empty has no accounts, and settings over the kit's reach
// the server: with a setup token, setup is open.
func TestEmpty(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{Empty: true, Settings: map[string]string{"AMPLOP_SETUP_TOKEN": "a-setup-token-of-at-least-32-characters"}})
	var setup struct{ Data struct{ Status string } }

	getJSON(t, app.Client, app.URL.JoinPath("/api/v0/setup").String(), http.StatusOK, &setup)

	assert.Equal(t, "open", setup.Data.Status)
}

// The encryption keys and the public URL stay the kit's: the template's
// secrets and links depend on them.
func TestSettingsKept(t *testing.T) {
	t.Parallel()
	// Valid values amplop would take.
	settings := map[string]string{
		"AMPLOP_ENCRYPTION_KEYS": "1:AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=",
		"AMPLOP_PUBLIC_URL":      "https://other.example.com",
	}
	for name, value := range settings {
		t.Run(name, func(t *testing.T) {
			check := record(t, func(t testing.TB) {
				servertest.Start(t, servertest.Options{Settings: map[string]string{name: value}})
			})

			assert.True(t, check.Failed(), "Start took %s", name)
			assert.Contains(t, check.Messages(), name)
		})
	}
}

// With Gmail, the server is set up for the test's Google emulator: a
// member connects an account through its consent page, and a worker
// synchronizes the account's mail.
func TestGmail(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{Gmail: &googleSeed})
	member := app.Member(t)
	app.StartWorker(t)

	connectGmail(t, app, member)
	app.WaitForJobs(t)

	assert.Equal(t, []string{"Hello"}, conversationSubjects(t, app, member, "inbox"))
}
