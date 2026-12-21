package apitests

import (
	"net/http"
	"testing"

	"amplop/internal/server/servertest"
)

const (
	registrationSettingsPath = "/api/v0/registration/settings"
	registrationLinksPath    = "/api/v0/registration/links"
)

// The problem types of registration's refusals.
const (
	registrationClosedType = "/api/v0/problems/registration-closed"
)

// adminRegistration is registration as an administrator reads it.
type adminRegistration struct {
	Status            string
	SystemEmailTested bool     `json:"systemEmailTested"`
	AllowedActions    []string `json:"allowedActions"`
}

// readRegistration returns registration as api answers admin.
func readRegistration(t *testing.T, api *servertest.Copy, admin *http.Client) adminRegistration {
	t.Helper()
	var answer struct{ Data adminRegistration }
	getJSON(t, admin, api.URL.JoinPath(registrationSettingsPath).String(), http.StatusOK, &answer)
	return answer.Data
}

// linkRequest returns a visitor's request on api for a registration link
// to email.
func linkRequest(t *testing.T, api *servertest.Copy, email string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(registrationLinksPath).String(), `{"email":"`+email+`"}`)
}

// registrationLinkCount returns how many registration links deployment's
// database holds.
func registrationLinkCount(t *testing.T, deployment *servertest.Deployment) int {
	t.Helper()
	return savedRows(t, deployment, "SELECT count(*) FROM registration_links")
}
