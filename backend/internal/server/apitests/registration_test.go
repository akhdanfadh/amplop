package apitests

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/server/servertest"
)

const (
	registrationSettingsPath = "/api/v0/registration/settings"
	registrationLinksPath    = "/api/v0/registration/links"
	registrationRedeemPath   = registrationLinksPath + "/redeem"
	registerCompletePath     = "/register/complete"
)

// memberPassword is the password a visitor chooses in these tests.
const memberPassword = "kate's test password"

// The bodies of Save Registration Settings.
const (
	openBody  = `{"open":true}`
	closeBody = `{"open":false}`
)

// The problem types of registration's refusals.
const (
	systemEmailNotTestedType      = "/api/v0/problems/system-email-not-tested"
	registrationClosedType        = "/api/v0/problems/registration-closed"
	registrationAccountExistsType = "/api/v0/problems/registration-account-exists"
	registrationLinkInvalidType   = "/api/v0/problems/registration-link-invalid"
	registrationThrottledType     = "/api/v0/problems/registration-throttled"
)

// registrationLinkCleanup is the worker's schedule that deletes expired
// registration links.
const registrationLinkCleanup = "amplop.cleanup.registration-links"

// registrationAttemptCleanup is the worker's schedule that deletes old
// registration attempts.
const registrationAttemptCleanup = "amplop.cleanup.registration-attempts"

// Statements a test runs in a transaction of its own to hold what
// registration's writes wait for.
const (
	// lockRegistrationAttempts takes the advisory lock every registration
	// request shares.
	lockRegistrationAttempts = "SELECT pg_advisory_xact_lock(hashtextextended('amplop.registration-attempt', 0))"
	// lockRegistrationRow takes the registration row, which completions
	// lock and a save's write waits for.
	lockRegistrationRow = "SELECT open FROM registration FOR UPDATE"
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

// testedMailServer saves system email settings on api as admin that pass
// a test message: a mail server of the test's own, which it returns.
func testedMailServer(t *testing.T, api *servertest.Copy, admin *http.Client) *smtptest.Server {
	t.Helper()
	mailServer := useMailServer(t, api, admin)
	status, body := sendRequest(t, admin, testMessageRequest(t, api, servertest.AdminEmail))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	return mailServer
}

// openRegistration opens registration on api as admin, with system email
// settings that passed a test: a mail server of the test's own, which it
// returns.
func openRegistration(t *testing.T, api *servertest.Copy, admin *http.Client) *smtptest.Server {
	t.Helper()
	mailServer := testedMailServer(t, api, admin)
	status, body := sendRequest(t, admin, settingsSave(t, api, openBody))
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

// sendLink asks api for a registration link to email, as a visitor, and
// returns the secret of the link mailServer received last.
func sendLink(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, mailServer *smtptest.Server, email string) string {
	t.Helper()
	status, body := sendRequest(t, deployment.Client, linkRequest(t, api, email))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	messages := mailServer.Messages()
	require.NotEmpty(t, messages)
	return linkSecret(t, messages[len(messages)-1], registerCompletePath)
}

// completionRequest returns a visitor's request on api that completes
// registration with secret, email and password.
func completionRequest(t *testing.T, api *servertest.Copy, secret, email, password string) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]string{"secret": secret, "email": email, "password": password})
	require.NoError(t, err)
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(registrationRedeemPath).String(), string(body))
}

// registeredEvent is a member-registered audit event.
type registeredEvent struct {
	Actor  *int64
	Target int64
	At     time.Time
}

// registeredEvents returns the member-registered events, oldest first.
func registeredEvents(t *testing.T, deployment *servertest.Deployment) []registeredEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT actor_user_id, target_user_id, occurred_at FROM audit_events WHERE action = 'member-registered' ORDER BY id")
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[registeredEvent])
	require.NoError(t, err)
	for i := range events {
		events[i].At = events[i].At.UTC()
	}
	return events
}

// memberIDs returns the IDs of the accounts with email, lowest first.
func memberIDs(t *testing.T, deployment *servertest.Deployment, email string) []int64 {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT id FROM users WHERE email = $1 ORDER BY id", email)
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	require.NoError(t, err)
	return ids
}

// registrationLink is a saved registration link.
type registrationLink struct {
	TokenHash []byte
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// registrationLinks returns the saved registration links, oldest first.
func registrationLinks(t *testing.T, deployment *servertest.Deployment) []registrationLink {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT token_hash, email, created_at, expires_at FROM registration_links ORDER BY created_at, token_hash")
	require.NoError(t, err)
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[registrationLink])
	require.NoError(t, err)
	for i := range links {
		links[i].CreatedAt, links[i].ExpiresAt = links[i].CreatedAt.UTC(), links[i].ExpiresAt.UTC()
	}
	return links
}

// registrationAttempt is a saved registration request.
type registrationAttempt struct {
	Email        string
	ClientPrefix string
	Outcome      string
	CreatedAt    time.Time
}

// registrationAttempts returns the saved registration requests, oldest
// first.
func registrationAttempts(t *testing.T, deployment *servertest.Deployment) []registrationAttempt {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT email, client_prefix, outcome, created_at FROM registration_attempts ORDER BY id")
	require.NoError(t, err)
	attempts, err := pgx.CollectRows(rows, pgx.RowToStructByPos[registrationAttempt])
	require.NoError(t, err)
	for i := range attempts {
		attempts[i].CreatedAt = attempts[i].CreatedAt.UTC()
	}
	return attempts
}

// saveAttempts saves n registration requests for email from client with
// outcome, made at at.
func saveAttempts(t *testing.T, deployment *servertest.Deployment, n int, email, client, outcome string, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO registration_attempts (email, client_prefix, outcome, created_at)
		SELECT $1, $2, $3, $4 FROM generate_series(1, $5::int)`, email, client, outcome, at, n)
	require.NoError(t, err)
}

// The worker's cleanup deletes links that expired an hour or more ago,
// through more than one batch, and keeps the rest.
func TestRegistrationLinkCleanup(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	now := deployment.Clock.Now()
	// More expired links than one batch deletes.
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO registration_links (token_hash, email, created_at, expires_at)
		SELECT sha256(n::text::bytea), 'visitor' || n || '@example.org', $1::timestamptz - interval '2 days', $1::timestamptz - interval '1 hour'
		FROM generate_series(1, 1001) AS n`, now)
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), `INSERT INTO registration_links (token_hash, email, created_at, expires_at)
		VALUES (decode('01', 'hex'), 'kept@example.org', $1::timestamptz - interval '2 days', $1::timestamptz - interval '59 minutes'),
			(decode('02', 'hex'), 'kept@example.org', $1, $1::timestamptz + interval '1 day')`, now)
	require.NoError(t, err)

	_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), registrationLinkCleanup)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	links := registrationLinks(t, deployment)
	require.Len(t, links, 2)
	assert.Equal(t, [][]byte{{1}, {2}}, [][]byte{links[0].TokenHash, links[1].TokenHash})
}

// The worker's cleanup deletes attempts no limit has counted for an hour
// or more, through more than one batch, and keeps the rest.
func TestRegistrationAttemptCleanup(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	now := deployment.Clock.Now()
	// More old attempts than one batch deletes.
	saveAttempts(t, deployment, 1001, "old@example.org", otherClient, "link", now.Add(-25*time.Hour))
	kept := now.Add(-25*time.Hour + time.Minute)
	saveAttempts(t, deployment, 1, "kept@example.org", otherClient, "link", kept)

	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), registrationAttemptCleanup)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	assert.Equal(t, []registrationAttempt{{"kept@example.org", otherClient, "link", kept}}, registrationAttempts(t, deployment))
}
