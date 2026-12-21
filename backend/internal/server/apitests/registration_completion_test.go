package apitests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// A delivered link creates a verified member with its email, and one
// member-registered event with no actor.
func TestRegistrationCompletion(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		// after changes the deployment once the link is delivered.
		after func(t *testing.T, api *servertest.Copy, admin *http.Client)
	}{
		{
			// A pause holds back only links not yet sent.
			name: "while paused, a delivered link completes",
			after: func(t *testing.T, api *servertest.Copy, admin *http.Client) {
				t.Helper()
				pauseRegistration(t, api, admin)
				require.Equal(t, "paused", readRegistration(t, api, admin).Status)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := openRegistration(t, api, admin)
			events := registeredEvents(t, deployment)
			const email = "kate@example.org"
			secret := sendLink(t, deployment, api, mailServer, email)
			tt.after(t, api, admin)

			status, body := sendRequest(t, deployment.Client, completionRequest(t, api, secret, email, memberPassword))

			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			ids := memberIDs(t, deployment, email)
			require.Len(t, ids, 1)
			assert.Equal(t, []registeredEvent{{Target: ids[0], At: deployment.Clock.Now()}}, registeredEvents(t, deployment)[len(events):])
		})
	}
}

// A completion registration refuses answers why, and creates no member.
func TestRegistrationCompletionRefused(t *testing.T) {
	t.Parallel()

	// Links stay until they expire, so the same link completed again finds
	// the account it made.
	t.Run("same link again", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		mailServer := openRegistration(t, api, admin)
		events := registeredEvents(t, deployment)
		const email = "kate@example.org"
		secret := sendLink(t, deployment, api, mailServer, email)
		status, body := sendRequest(t, deployment.Client, completionRequest(t, api, secret, email, memberPassword))
		require.Equal(t, http.StatusCreated, status, "body: %s", body)

		status, body = sendRequest(t, deployment.Client, completionRequest(t, api, secret, email, memberPassword))

		require.Equal(t, http.StatusConflict, status, "body: %s", body)
		problemType, _ := problemOf(t, body)
		assert.Equal(t, registrationAccountExistsType, problemType)
		assert.Len(t, memberIDs(t, deployment, email), 1)
		assert.Len(t, registeredEvents(t, deployment)[len(events):], 1)
	})
}
