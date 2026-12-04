package apitests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// The "with users" template holds a signed-in administrator with
// two-factor authentication and a signed-in member, made through the API.
func TestWithUsers(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	cases := map[string]struct {
		client                *http.Client
		email, role           string
		totpEnabled, verified bool
	}{
		"administrator": {client: deployment.Admin(t), email: servertest.AdminEmail, role: "admin", totpEnabled: true},
		"member":        {client: deployment.Member(t), email: servertest.MemberEmail, role: "member", verified: true},
	}
	var members struct {
		Data struct {
			Members []struct {
				Email         string
				Role          string
				TOTPEnabled   bool `json:"totpEnabled"`
				EmailVerified bool `json:"emailVerified"`
			}
		}
	}
	getJSON(t, deployment.Admin(t), api.URL.JoinPath("/api/v0/members").String(), http.StatusOK, &members)
	require.Len(t, members.Data.Members, 2)

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			var current struct{ Data struct{ Email, Role string } }
			getJSON(t, c.client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)

			assert.Equal(t, c.email, current.Data.Email)
			assert.Equal(t, c.role, current.Data.Role)
			for _, m := range members.Data.Members {
				if m.Email == c.email {
					assert.Equal(t, c.role, m.Role)
					assert.Equal(t, c.totpEnabled, m.TOTPEnabled)
					assert.Equal(t, c.verified, m.EmailVerified)
				}
			}
		})
	}
}

// The template's system email settings point at port 1 on this machine,
// which stays closed whatever port a test's own mail server takes, so mail
// a test does not set up fails at connect.
func TestWithUsersMailClosed(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	var settings struct {
		Data struct {
			Settings struct {
				Host string
				Port int
			}
		}
	}

	getJSON(t, deployment.Admin(t), api.URL.JoinPath("/api/v0/system-email").String(), http.StatusOK, &settings)

	assert.Equal(t, "127.0.0.1", settings.Data.Settings.Host)
	assert.Equal(t, 1, settings.Data.Settings.Port)
}

// The administrator signs in with the password and the authenticator code
// [servertest.Deployment.AdminCode] gives at the test's clock.
func TestAdminCode(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})

	resp := post(t, deployment.Client, api.URL.JoinPath("/api/v0/sessions").String(), `{"email":"`+servertest.AdminEmail+`","password":"`+servertest.AdminPassword+`"}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	resp = post(t, deployment.Client, api.URL.JoinPath("/api/v0/sessions/totp").String(), `{"code":"`+deployment.AdminCode(t)+`"}`)

	assert.Equal(t, http.StatusCreated, resp.StatusCode)
}
