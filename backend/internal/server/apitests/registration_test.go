package apitests

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/server/servertest"
)

const (
	registrationSettingsPath = "/api/v0/registration/settings"
	registrationLinksPath    = "/api/v0/registration/links"
)

// The bodies of Save Registration Settings.
const (
	openBody  = `{"open":true}`
	closeBody = `{"open":false}`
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

// settingsSave returns a request on api that saves registration's
// settings with body, e.g. [openBody].
func settingsSave(t *testing.T, api *servertest.Copy, body string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPut, api.URL.JoinPath(registrationSettingsPath).String(), body)
}

// savedRegistration returns the settings a 200 answer body holds.
func savedRegistration(t *testing.T, body []byte) adminRegistration {
	t.Helper()
	var answer struct{ Data adminRegistration }
	require.NoError(t, json.Unmarshal(body, &answer))
	return answer.Data
}

// openRegistration opens registration on api as admin, with system email
// settings that passed a test: a mail server of the test's own, which it
// returns.
func openRegistration(t *testing.T, api *servertest.Copy, admin *http.Client) *smtptest.Server {
	t.Helper()
	mailServer := useMailServer(t, api, admin)
	status, body := sendRequest(t, admin, testMessageRequest(t, api, servertest.AdminEmail))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	status, body = sendRequest(t, admin, settingsSave(t, api, openBody))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	require.Equal(t, "open", savedRegistration(t, body).Status)
	return mailServer
}

// pauseRegistration saves new system email settings on api as admin, which
// have not passed a test, so an open registration pauses. It returns their
// mail server.
func pauseRegistration(t *testing.T, api *servertest.Copy, admin *http.Client) *smtptest.Server {
	t.Helper()
	mailServer := &smtptest.Server{Security: systememail.SecurityNone}
	status, body := saveSystemEmail(t, api, admin, plainSettings(mailServer.Start(t)))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	return mailServer
}

// registrationEvent is an audit event of an administrator opening or
// closing registration.
type registrationEvent struct {
	Action string
	Actor  *int64
	Target *int64
	At     time.Time
}

// registrationEvents returns the registration-opened and
// registration-closed events, oldest first.
func registrationEvents(t *testing.T, deployment *servertest.Deployment) []registrationEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT action, actor_user_id, target_user_id, occurred_at FROM audit_events WHERE action IN ('registration-opened', 'registration-closed') ORDER BY id")
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[registrationEvent])
	require.NoError(t, err)
	for i := range events {
		events[i].At = events[i].At.UTC()
	}
	return events
}
