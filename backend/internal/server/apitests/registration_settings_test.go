package apitests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// A save that asks for the state already saved succeeds, answers the
// settings as they stand, and saves and records nothing: also an open
// while the system email settings have not passed a test.
func TestRegistrationSettingsKeeps(t *testing.T) {
	t.Parallel()

	t.Run("open again", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		openRegistration(t, api, admin)
		events := registrationEvents(t, deployment)

		status, body := sendRequest(t, admin, settingsSave(t, api, openBody))

		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.Equal(t, "open", savedRegistration(t, body).Status)
		assert.Equal(t, events, registrationEvents(t, deployment))
	})

	t.Run("open again while paused", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		openRegistration(t, api, admin)
		pauseRegistration(t, api, admin)
		events := registrationEvents(t, deployment)

		status, body := sendRequest(t, admin, settingsSave(t, api, openBody))

		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.Equal(t, "paused", savedRegistration(t, body).Status)
		assert.Equal(t, events, registrationEvents(t, deployment))
	})

	t.Run("close again", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		events := registrationEvents(t, deployment)

		status, body := sendRequest(t, admin, settingsSave(t, api, closeBody))

		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.Equal(t, "closed", savedRegistration(t, body).Status)
		assert.Equal(t, events, registrationEvents(t, deployment))
	})
}
