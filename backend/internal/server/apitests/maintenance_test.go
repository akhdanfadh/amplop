package apitests

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

const (
	maintenancePath      = "/api/v0/maintenance"
	underMaintenanceType = "/api/v0/problems/under-maintenance"
	invalidPasswordType  = "/api/v0/problems/invalid-password"
)

// startMaintenance puts the deployment under maintenance as its operator does.
func startMaintenance(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.StartMaintenance(t)
	require.NoError(t, err)
}

// startRestoreMaintenance puts the deployment under a restore's maintenance
// straight in its database, while a copy runs: a recorded restore, which
// [TestMaintenanceAfterRestore] holds, needs every copy stopped and signs
// everyone out. No test message has passed since, so its end is refused while
// a member's password would expire; [passTestSinceRestore] passes one.
func startRestoreMaintenance(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE maintenance SET active = true, reason = 'restore'")
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), "UPDATE database_generation SET restored_at = $1", deployment.Clock.Now())
	require.NoError(t, err)
}

// underMaintenance returns whether api tells a visitor that amplop is under
// maintenance.
func underMaintenance(t *testing.T, api *servertest.Copy) bool {
	t.Helper()
	var answer struct {
		Data struct {
			UnderMaintenance bool `json:"underMaintenance"`
		}
	}
	getJSON(t, servertest.NewClient(t), api.URL.JoinPath(maintenancePath).String(), http.StatusOK, &answer)
	return answer.Data.UnderMaintenance
}

// sessionMaintenance is what a session's read says of maintenance.
type sessionMaintenance struct {
	UnderMaintenance bool   `json:"underMaintenance"`
	Reason           string `json:"maintenanceReason"` // empty for null
	KeptOut          bool   `json:"keptOut"`
}

// readSessionMaintenance returns what client's session on api says of
// maintenance.
func readSessionMaintenance(t *testing.T, api *servertest.Copy, client *http.Client) sessionMaintenance {
	t.Helper()
	var current struct{ Data sessionMaintenance }
	getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	return current.Data
}

// maintenanceSave returns a request on api that saves maintenance with body.
func maintenanceSave(t *testing.T, api *servertest.Copy, body string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPut, api.URL.JoinPath(maintenancePath).String(), body)
}

// startBody returns the body of Save Maintenance that starts it with password.
func startBody(t *testing.T, password string) string {
	t.Helper()
	return maintenanceBody(t, true, password)
}

// endBody returns the body of Save Maintenance that ends it with password.
func endBody(t *testing.T, password string) string {
	t.Helper()
	return maintenanceBody(t, false, password)
}

// maintenanceBody returns the body of Save Maintenance with underMaintenance
// and password.
func maintenanceBody(t *testing.T, underMaintenance bool, password string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"underMaintenance": underMaintenance, "currentPassword": password})
	require.NoError(t, err)
	return string(body)
}

// The audit events of maintenance.
const (
	maintenanceStarted = "maintenance-started"
	maintenanceEnded   = "maintenance-ended"
)

// maintenanceEvent is an audit event of a start or an end of maintenance.
type maintenanceEvent struct {
	Actor  *int64
	Target *int64
	At     time.Time
}

// maintenanceEvents returns the events of action, oldest first.
func maintenanceEvents(t *testing.T, deployment *servertest.Deployment, action string) []maintenanceEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT actor_user_id, target_user_id, occurred_at FROM audit_events WHERE action = $1 ORDER BY id", action)
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[maintenanceEvent])
	require.NoError(t, err)
	for i := range events {
		events[i].At = events[i].At.UTC()
	}
	return events
}

// restoreBackup makes a backup of the deployment, whose only copy is api,
// loads it, records the restore if recorded, and returns a new copy started
// on it.
func restoreBackup(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, recorded bool) *servertest.Copy {
	t.Helper()
	restore := deployment.Backup(t)
	api.Stop(t)
	restore(t)
	if recorded {
		recordRestore(t, deployment)
	}
	return deployment.StartCopy(t, servertest.CopyOptions{})
}

// signInAdmin signs the template's administrator in on api from a new browser,
// with password and code, and returns its client.
func signInAdmin(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) *http.Client {
	t.Helper()
	client := servertest.NewClient(t)
	startCodeSignIn(t, api, client, servertest.AdminEmail)
	status, body := sendRequest(t, client, codeRequest(t, api, deployment.AdminCode(t)))
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	return client
}

// A recorded restore puts amplop under maintenance, each time: a member is
// refused at sign-in, an administrator gets in and ends it, and the member
// signs in again.
func TestMaintenanceAfterRestore(t *testing.T) {
	t.Parallel()
	// Given a backup restored and recorded, and maintenance ended after it.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := restoreBackup(t, deployment, deployment.StartCopy(t, servertest.CopyOptions{}), true)
	require.True(t, underMaintenance(t, api))
	keepPasswords(t, deployment)
	_, err := deployment.EndMaintenance(t)
	require.NoError(t, err)
	require.False(t, underMaintenance(t, api))

	// When another backup is restored and recorded.
	api = restoreBackup(t, deployment, api, true)

	// Then only an administrator gets in.
	assert.True(t, underMaintenance(t, api))
	status, body := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, servertest.MemberPassword)
	require.Equal(t, http.StatusForbidden, status, "body: %s", body)
	typ, _ := problemOf(t, body)
	assert.Equal(t, underMaintenanceType, typ)
	admin := signInAdmin(t, deployment, api)
	assert.Equal(t, sessionMaintenance{UnderMaintenance: true, Reason: "restore"}, readSessionMaintenance(t, api, admin))

	// And once they ended it, with passwords kept, the member does too.
	keepPasswords(t, deployment)
	status, body = sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.False(t, underMaintenance(t, api))
	assert.Zero(t, readSessionMaintenance(t, api, admin))
	signInAs(t, api, servertest.MemberEmail, "after maintenance")
}

// A restore nobody recorded refuses nobody: amplop cannot know of it.
func TestMaintenanceUnrecordedRestore(t *testing.T) {
	t.Parallel()
	// Given a backup restored and not recorded.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := restoreBackup(t, deployment, deployment.StartCopy(t, servertest.CopyOptions{}), false)

	// When a member signs in.
	status, body := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, servertest.MemberPassword)

	// Then they are in.
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.False(t, underMaintenance(t, api))
}

// Under maintenance a sign-in says so only to a member who typed the right
// password, gives them nothing, and does not count as a failure.
func TestMaintenanceSignIn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, email, password string
		// change is run on the member's account first, empty for none.
		change   string
		status   int
		problem  string // empty for a sign-in that goes on
		failures int    // sign-ins that count toward the limit
	}{
		{"a member's right password is refused", servertest.MemberEmail, servertest.MemberPassword, "", http.StatusForbidden, underMaintenanceType, 0},
		{"a member with two-factor is refused before the code", servertest.MemberEmail, servertest.MemberPassword,
			"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id) VALUES ($1, '1', 'ciphertext', now(), now(), gen_random_uuid())",
			http.StatusForbidden, underMaintenanceType, 0},
		{"a wrong password reads as ever", servertest.MemberEmail, "a wrong password", "", http.StatusUnauthorized, invalidCredentialsType, 1},
		{"a deactivated member reads that they are", servertest.MemberEmail, servertest.MemberPassword, deactivateMember, http.StatusForbidden, accountDeactivatedType, 0},
		{"an administrator goes on to the code", servertest.AdminEmail, servertest.AdminPassword, "", http.StatusCreated, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given amplop under maintenance.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			if c.change != "" {
				_, err := deployment.DB.Exec(t.Context(), c.change, memberID(t, deployment, servertest.MemberEmail))
				require.NoError(t, err)
			}
			startMaintenance(t, deployment)
			sessions := countRows(t, deployment, "transient.sessions")

			// When the account signs in.
			got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, c.email, c.password))

			// Then
			require.Equal(t, c.status, got.status, "body: %s", got.body)
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
			assert.Equal(t, c.failures, countAttempts(t, deployment, signInAttempts))
			if c.problem == "" {
				assert.JSONEq(t, signInCodeBody, string(got.body))
				return
			}
			typ, _ := problemOf(t, got.body)
			assert.Equal(t, c.problem, typ)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Zero(t, countRows(t, deployment, "transient.sign_in_challenges"))
		})
	}
}

// A restore's maintenance is one also when its backup was made during a
// maintenance started by hand.
func TestMaintenanceAfterRestoreOfMaintenance(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance started by hand.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startMaintenance(t, deployment)
	require.Equal(t, "by-hand", readSessionMaintenance(t, api, deployment.Admin(t)).Reason)

	// When its backup is restored and recorded.
	api = restoreBackup(t, deployment, api, true)
	admin := signInAdmin(t, deployment, api)

	// Then
	assert.Equal(t, sessionMaintenance{UnderMaintenance: true, Reason: "restore"}, readSessionMaintenance(t, api, admin))
}

// Under maintenance every session says whether it is kept out, and a member's
// still counts as used; an administrator's goes on.
func TestMaintenanceSession(t *testing.T) {
	t.Parallel()
	// Given a member and an administrator signed in, and then maintenance, long
	// enough after that a request saves the session's last use.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	deployment.Clock.Advance(session.TouchInterval)
	startMaintenance(t, deployment)

	// When each asks who is signed in, and the administrator for the members.
	members := readSessionMaintenance(t, api, member)
	administrators := readSessionMaintenance(t, api, admin)
	status, _ := sendRequest(t, admin, jsonRequest(t, http.MethodGet, api.URL.JoinPath("/api/v0/members").String(), ""))

	// Then
	assert.Equal(t, sessionMaintenance{UnderMaintenance: true, Reason: "by-hand", KeptOut: true}, members)
	assert.Equal(t, sessionMaintenance{UnderMaintenance: true, Reason: "by-hand"}, administrators)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, deployment.Clock.Now(), newestSession(t, deployment, memberID(t, deployment, servertest.MemberEmail)).LastUsedAt)
}

// Under maintenance a member's session is refused whatever else it asks, and
// nothing is saved.
func TestMaintenanceSessionRefused(t *testing.T) {
	t.Parallel()
	// Given a signed-in member, and then maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	startMaintenance(t, deployment)
	const onHold = `{"type":"/api/v0/problems/session-on-hold","status":403,"title":"Session on hold",
		"detail":"Only administrators can use amplop during maintenance. Try again afterwards."}`

	for _, c := range []struct{ name, method, path, body string }{
		{"reads mail", http.MethodGet, "/api/v0/places", ""},
		{"changes mail", http.MethodPost, "/api/v0/labels", `{"name":"Work"}`},
		{"sets up two-factor", http.MethodPost, totpPath, `{"currentPassword":"` + servertest.MemberPassword + `"}`},
		{"calls an administrator's operation", http.MethodGet, "/api/v0/members", ""},
	} {
		t.Run("the member "+c.name, func(t *testing.T) {
			// When
			got := answerOf(t, member, jsonRequest(t, c.method, api.URL.JoinPath(c.path).String(), c.body))

			// Then it is refused for maintenance.
			assertProblem(t, onHold, got)
		})
	}

	assert.Zero(t, rowsOf(t, deployment, "user_totp", memberID(t, deployment, servertest.MemberEmail)))
}

// A member's session that maintenance kept out works again after it.
func TestMaintenanceSessionAfterEnd(t *testing.T) {
	t.Parallel()
	// Given a signed-in member whom maintenance refused.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	places := api.URL.JoinPath("/api/v0/places").String()
	startMaintenance(t, deployment)
	getJSON(t, member, places, http.StatusForbidden, &struct{}{})

	// When it ends.
	_, err := deployment.EndMaintenance(t)
	require.NoError(t, err)

	// Then
	assert.Zero(t, readSessionMaintenance(t, api, member))
	getJSON(t, member, places, http.StatusOK, &struct{}{})
}

// A member can sign out under maintenance, e.g. on a shared computer.
func TestMaintenanceSignOut(t *testing.T) {
	t.Parallel()
	// Given a signed-in member, and then maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	startMaintenance(t, deployment)

	// When they sign out.
	status, body := sendRequest(t, member, currentRequest(t, api, http.MethodDelete))

	// Then their session has ended.
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.Zero(t, rowsOf(t, deployment, "transient.sessions", memberID(t, deployment, servertest.MemberEmail)))
}

// A member who proved their password before maintenance started finishes
// signing in, to a session that maintenance keeps out.
func TestMaintenanceCodeStep(t *testing.T) {
	t.Parallel()
	// Given a member with two-factor at the code step, and then maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET role = 'member' WHERE email = $1", servertest.AdminEmail)
	require.NoError(t, err)
	client := servertest.NewClient(t)
	startCodeSignIn(t, api, client, servertest.AdminEmail)
	startMaintenance(t, deployment)

	// When they send the code.
	status, body := sendRequest(t, client, codeRequest(t, api, deployment.AdminCode(t)))

	// Then
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.True(t, readSessionMaintenance(t, api, client).KeptOut)
}

// Under maintenance no visitor registers, whatever registration's settings
// say, which stay as they are: a link sent before is refused for maintenance,
// before anyone looks at it, and works afterwards.
func TestMaintenanceRegistration(t *testing.T) {
	t.Parallel()
	// Given open registration with a link sent, and then maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	mailServer := openRegistration(t, api, admin)
	secret := sendLink(t, deployment, api, mailServer, "kate@example.org")
	sent := len(mailServer.Messages())
	startMaintenance(t, deployment)

	const closed = `{"type":"` + registrationClosedType + `","status":409,"title":"Registration not open","detail":"Registration is not open right now."}`
	const refused = `{"type":"` + underMaintenanceType + `","status":403,"title":"Under maintenance",
		"detail":"You can't create an account during maintenance. Try again afterwards."}`
	for name, c := range map[string]struct {
		request *http.Request
		want    string
	}{
		"a request for a link": {linkRequest(t, api, "liam@example.org"), closed},
		"a link sent before":   {completionRequest(t, api, secret, "kate@example.org", memberPassword), refused},
		"an unknown link":      {completionRequest(t, api, base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "kate@example.org", memberPassword), refused},
	} {
		t.Run(name, func(t *testing.T) {
			// When a visitor sends it.
			got := answerOf(t, deployment.Client, c.request)

			// Then
			assertProblem(t, c.want, got)
		})
	}
	assert.False(t, visitorAvailability(t, api))
	assert.Len(t, mailServer.Messages(), sent)
	assert.Equal(t, "open", readRegistration(t, api, admin).Status)

	// And after maintenance the link works, and visitors can ask again.
	_, err := deployment.EndMaintenance(t)
	require.NoError(t, err)
	assert.True(t, visitorAvailability(t, api))
	status, body := sendRequest(t, deployment.Client, completionRequest(t, api, secret, "kate@example.org", memberPassword))
	assert.Equal(t, http.StatusCreated, status, "body: %s", body)
	sendLink(t, deployment, api, mailServer, "liam@example.org")
}

// Under maintenance a request for a reset link is refused alike for every
// address, administrators' too, so the answer tells nobody which has an
// account, and nothing is counted or sent.
func TestMaintenancePasswordReset(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startMaintenance(t, deployment)
	const want = `{"type":"` + underMaintenanceType + `","status":403,"title":"Under maintenance",
		"detail":"Password resets are off during maintenance. Try again later."}`

	for _, email := range []string{servertest.MemberEmail, servertest.AdminEmail, "nobody@example.org"} {
		t.Run(email, func(t *testing.T) {
			// When a link is asked for email.
			got := answerOf(t, deployment.Client, resetRequest(t, api, email))

			// Then
			assertProblem(t, want, got)
			assert.Empty(t, countedRequests(t, deployment))
			assert.Empty(t, savedInputs(t, deployment, resetLinkWorkflow))
		})
	}

	// And after maintenance it is accepted.
	_, err := deployment.EndMaintenance(t)
	require.NoError(t, err)
	askResetLink(t, deployment, api, servertest.MemberEmail)
}

// While amplop can't read whether it is under maintenance, it answers 500
// rather than let anyone through, and logs why.
func TestMaintenanceUnread(t *testing.T) {
	t.Parallel()
	// Given open registration with a link sent, and then a database without the
	// state.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := openRegistration(t, api, deployment.Admin(t))
	secret := sendLink(t, deployment, api, mailServer, "kate@example.org")
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE maintenance RENAME TO gone")
	require.NoError(t, err)

	for _, c := range []struct {
		name    string
		request *http.Request
	}{
		{"maintenance", emptyRequest(t, api, http.MethodGet, maintenancePath)},
		{"a sign-in", signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)},
		{"whether registration is open", emptyRequest(t, api, http.MethodGet, "/api/v0/registration")},
		{"a registration link", completionRequest(t, api, secret, "kate@example.org", memberPassword)},
		{"a request for a reset link", resetRequest(t, api, servertest.MemberEmail)},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := len(api.Logs())

			// When a visitor asks.
			got := answerOf(t, servertest.NewClient(t), servertest.ExpectStatus(c.request, http.StatusInternalServerError))

			// Then
			require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Contains(t, api.Logs()[before:], "read maintenance: ")
		})
	}
}

// An administrator ends maintenance once, with their password, and one event
// names them; ending it again changes and records nothing.
func TestMaintenanceEnd(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	startMaintenance(t, deployment)
	id := adminID(t, deployment)
	endedAt := deployment.Clock.Now()

	// When an administrator ends it.
	status, body := sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))

	// Then
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.False(t, underMaintenance(t, api))
	assert.Equal(t, []maintenanceEvent{{Actor: &id, At: endedAt}}, maintenanceEvents(t, deployment, maintenanceEnded))
	assert.Zero(t, countAttempts(t, deployment, signInAttempts))

	// And again
	deployment.Clock.Advance(time.Minute)
	status, body = sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.Len(t, maintenanceEvents(t, deployment, maintenanceEnded), 1)
}

// An administrator starts maintenance, and one event names them.
func TestMaintenanceStart(t *testing.T) {
	t.Parallel()
	// Given a signed-in administrator.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	id := adminID(t, deployment)
	startedAt := deployment.Clock.Now()

	// When they start it.
	status, body := sendRequest(t, admin, maintenanceSave(t, api, startBody(t, servertest.AdminPassword)))

	// Then
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.True(t, underMaintenance(t, api))
	assert.Equal(t, sessionMaintenance{UnderMaintenance: true, Reason: "by-hand"}, readSessionMaintenance(t, api, admin))
	assert.Equal(t, []maintenanceEvent{{Actor: &id, At: startedAt}}, maintenanceEvents(t, deployment, maintenanceStarted))
}

// A start during maintenance changes and records nothing: one a restore started
// stays the restore's, whose end asks to check what the backup brought back.
func TestMaintenanceStartAgain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		reason string
		start  func(*testing.T, *servertest.Deployment)
	}{
		{"by-hand", startMaintenance},
		{"restore", startRestoreMaintenance},
	} {
		t.Run(c.reason, func(t *testing.T) {
			t.Parallel()
			// Given amplop under maintenance for the reason.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			c.start(t, deployment)
			before := maintenanceEvents(t, deployment, maintenanceStarted)

			// When an administrator starts it.
			status, body := sendRequest(t, admin, maintenanceSave(t, api, startBody(t, servertest.AdminPassword)))

			// Then
			require.Equal(t, http.StatusNoContent, status, "body: %s", body)
			assert.Equal(t, sessionMaintenance{UnderMaintenance: true, Reason: c.reason}, readSessionMaintenance(t, api, admin))
			assert.Equal(t, before, maintenanceEvents(t, deployment, maintenanceStarted))
		})
	}
}

// Only an administrator starts or ends maintenance.
func TestMaintenanceSaveMember(t *testing.T) {
	t.Parallel()
	for name, starts := range map[string]bool{"a start": true, "an end": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a signed-in member, without maintenance, which would refuse
			// them for itself.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})

			// When they send it with their own password.
			status, body := sendRequest(t, deployment.Member(t),
				maintenanceSave(t, api, maintenanceBody(t, starts, servertest.MemberPassword)))

			// Then
			require.Equal(t, http.StatusForbidden, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, "/api/v0/problems/forbidden", typ)
			assert.False(t, underMaintenance(t, api))
		})
	}
}

// The second of two starts at once finds amplop under maintenance, so it
// answers the same and records nothing.
func TestMaintenanceStartWaits(t *testing.T) {
	t.Parallel()
	// Given two starts that wait for the state.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	holder := takeLocks(t, deployment, "SELECT active FROM maintenance FOR UPDATE")
	got := make([]awayAnswer, 2)
	var starts []<-chan error
	for i := range got {
		starts = append(starts, postgrestest.Blocked(t, deployment.DB,
			sendInto(&got[i], deployment.Admin(t), maintenanceSave(t, api, startBody(t, servertest.AdminPassword))),
			"start %d did not wait for the state", i))
	}

	// When it is let go.
	require.NoError(t, holder.Rollback(t.Context()))
	for _, started := range starts {
		require.NoError(t, postgrestest.Receive(t, started, "a start did not end"))
	}

	// Then
	assert.Equal(t, []int{http.StatusNoContent, http.StatusNoContent}, []int{got[0].status, got[1].status})
	assert.Len(t, maintenanceEvents(t, deployment, maintenanceStarted), 1)
}

// Starting and ending maintenance are refused without the administrator's own
// password, whatever amplop is at, so the request alone says that it is read. A
// refusal changes and records nothing. [TestPasswordProof] holds a start with a
// wrong one.
func TestMaintenanceSaveRefused(t *testing.T) {
	t.Parallel()
	type refusal struct {
		status            int
		problem, location string
		counted           int
	}
	leftOut := refusal{http.StatusUnprocessableEntity, validationType, "body.currentPassword", 0}
	empty := refusal{http.StatusUnprocessableEntity, invalidPasswordType, "body.currentPassword", 0}
	wrong := refusal{http.StatusUnprocessableEntity, invalidPasswordType, "body.currentPassword", 1}
	tooMany := refusal{http.StatusTooManyRequests, signInThrottledType, "", 0}
	const startWithout, endWithout = `{"underMaintenance":true}`, `{"underMaintenance":false}`
	for _, c := range []struct {
		name string
		// given starts the maintenance amplop is under, nil for none.
		given func(*testing.T, *servertest.Deployment)
		// earlier is how many wrong passwords were counted before.
		earlier int
		body    string
		want    refusal
	}{
		{"a start with the password left out", nil, 0, startWithout, leftOut},
		{"a start with an empty password", nil, 0, startBody(t, ""), empty},
		{"a start after too many wrong ones", nil, pairFailures, startBody(t, servertest.AdminPassword), tooMany},
		{"a second start with a wrong password", startMaintenance, 0, startBody(t, "a wrong password"), wrong},
		{"a start after a restore with a wrong password", startRestoreMaintenance, 0, startBody(t, "a wrong password"), wrong},
		{"an end by hand with the password left out", startMaintenance, 0, endWithout, leftOut},
		{"an end by hand with an empty password", startMaintenance, 0, endBody(t, ""), empty},
		{"an end by hand with a wrong password", startMaintenance, 0, endBody(t, "a wrong password"), wrong},
		{"an end after a restore with the password left out", startRestoreMaintenance, 0, endWithout, leftOut},
		{"an end after a restore with an empty password", startRestoreMaintenance, 0, endBody(t, ""), empty},
		{"an end after a restore with a wrong password", startRestoreMaintenance, 0, endBody(t, "a wrong password"), wrong},
		{"an end after too many wrong ones", startMaintenance, pairFailures, endBody(t, servertest.AdminPassword), tooMany},
		{"an end without maintenance with a wrong password", nil, 0, endBody(t, "a wrong password"), wrong},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			if c.given != nil {
				c.given(t, deployment)
			}
			if c.earlier > 0 {
				saveSignInFailures(t, deployment, servertest.AdminEmail, visitorClient, c.earlier, deployment.Clock.Now())
			}
			before, events := readSessionMaintenance(t, api, admin), auditEventCount(t, deployment)

			// When an administrator sends c.body.
			status, body := sendRequest(t, admin, maintenanceSave(t, api, c.body))

			// Then
			require.Equal(t, c.want.status, status, "body: %s", body)
			typ, location := problemOf(t, body)
			assert.Equal(t, c.want.problem, typ)
			assert.Equal(t, c.want.location, location)
			assert.Equal(t, before, readSessionMaintenance(t, api, admin))
			assert.Equal(t, events, auditEventCount(t, deployment))
			assert.Equal(t, c.earlier+c.want.counted, countAttempts(t, deployment, signInAttempts))
		})
	}
}

// The second of two ends at once finds that maintenance has ended, so it
// answers the same and records nothing.
func TestMaintenanceEndWaits(t *testing.T) {
	t.Parallel()
	// Given two ends that wait for the state.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startMaintenance(t, deployment)
	holder := takeLocks(t, deployment, "SELECT active FROM maintenance FOR UPDATE")
	got := make([]awayAnswer, 2)
	var ends []<-chan error
	for i := range got {
		ends = append(ends, postgrestest.Blocked(t, deployment.DB,
			sendInto(&got[i], deployment.Admin(t), maintenanceSave(t, api, endBody(t, servertest.AdminPassword))),
			"end %d did not wait for the state", i))
	}

	// When it is let go.
	require.NoError(t, holder.Rollback(t.Context()))
	for _, ended := range ends {
		require.NoError(t, postgrestest.Receive(t, ended, "an end did not end"))
	}

	// Then
	assert.Equal(t, []int{http.StatusNoContent, http.StatusNoContent}, []int{got[0].status, got[1].status})
	assert.Len(t, maintenanceEvents(t, deployment, maintenanceEnded), 1)
}

// An end that cannot be saved whole, its event included, answers 500, and
// changes and records nothing. The log names the write that failed.
func TestMaintenanceEndRollsBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, trigger, logged string }{
		{"state not saved", "CREATE TRIGGER refuse_write BEFORE UPDATE ON maintenance FOR EACH ROW EXECUTE FUNCTION refuse_write()", "save maintenance: "},
		{"event not recorded", "CREATE TRIGGER refuse_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_write()", "record maintenance-ended: "},
		{"expiry not recorded", "CREATE TRIGGER refuse_write BEFORE INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = 'member-passwords-expired') EXECUTE FUNCTION refuse_write()", "record the expiry of members' passwords: "},
		{"passwords not expired", "CREATE TRIGGER refuse_write BEFORE UPDATE ON users FOR EACH ROW EXECUTE FUNCTION refuse_write()", "expire members' passwords: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a database that refuses the write.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			startRestoreMaintenance(t, deployment)
			passTestSinceRestore(t, deployment, api)
			_, err := deployment.DB.Exec(t.Context(), refuseWrites+c.trigger)
			require.NoError(t, err)

			// When an administrator ends maintenance.
			status, body := sendRequest(t, deployment.Admin(t),
				servertest.ExpectStatus(maintenanceSave(t, api, endBody(t, servertest.AdminPassword)), http.StatusInternalServerError))

			// Then
			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused", "the cause stays in the log")
			assert.Contains(t, api.Logs(), c.logged)
			assert.True(t, underMaintenance(t, api))
			assert.Empty(t, expiredEmails(t, deployment))
			assert.Empty(t, maintenanceEvents(t, deployment, maintenanceEnded))
		})
	}
}

// A start that can't put a restored database under maintenance, can't stop the
// password of an administrator without two-factor, or can't save the notices of
// the restore, fails with the cause and serves nobody, and the restore stays
// recorded for the next start.
func TestMaintenanceNotStarted(t *testing.T) {
	t.Parallel()
	for _, table := range []string{"maintenance", "users", "restore_notices"} {
		t.Run(table, func(t *testing.T) {
			t.Parallel()
			// Given a recorded restore, whose database refuses to change table.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			deployment.Backup(t)(t)
			recordRestore(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), refuseWrites+"CREATE TRIGGER refuse_write BEFORE UPDATE ON "+table+" FOR EACH STATEMENT EXECUTE FUNCTION refuse_write()")
			require.NoError(t, err)

			// When
			err = deployment.LaunchCopy(t, servertest.CopyOptions{}).WaitExit(t)

			// Then
			require.ErrorContains(t, err, "prepare the restored database: ")
			require.ErrorContains(t, err, "write refused")
			assert.Equal(t, 1, savedRows(t, deployment, "SELECT count(*) FROM recorded_restore"))
		})
	}
}

// amplop end-maintenance ends a restore's maintenance beside a running copy,
// asks nothing, and its event names nobody; without maintenance it says that
// and changes nothing. [TestEndMaintenancePasswords] holds what it says of
// passwords.
func TestEndMaintenance(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance after a restore.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startRestoreMaintenance(t, deployment)
	keepPasswords(t, deployment)
	writers := noteWriters(t, deployment, "audit_events")

	// When the operator ends it.
	output, err := deployment.EndMaintenance(t)

	// Then
	require.NoError(t, err)
	assert.Contains(t, output, "check them in the app.\n")
	assert.False(t, underMaintenance(t, api))
	assert.Equal(t, []maintenanceEvent{{At: deployment.Clock.Now()}}, maintenanceEvents(t, deployment, maintenanceEnded))
	assert.Equal(t, []string{"amplop end-maintenance"}, writers())

	// And again
	output, err = deployment.EndMaintenance(t)
	require.NoError(t, err)
	assert.Equal(t, "amplop is not under maintenance. Nothing changed.\n", output)
	assert.Len(t, maintenanceEvents(t, deployment, maintenanceEnded), 1)
}

// amplop end-maintenance says nothing of a backup when no restore started the
// maintenance.
func TestEndMaintenanceByHand(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance started by hand, and an administrator whose
	// password an earlier restore stopped, which this end says nothing of.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startMaintenance(t, deployment)
	expirePasswords(t, deployment, "admin")

	// When the operator ends it.
	output, err := deployment.EndMaintenance(t)

	// Then
	require.NoError(t, err)
	assert.Equal(t, "Done. Maintenance has ended, and everyone can use amplop again.\n", output)
	assert.False(t, underMaintenance(t, api))
}

// Between amplop record-restore and the update that prepares the database,
// amplop end-maintenance changes nothing and says what to do: maintenance has
// not started yet, and would start after it.
func TestEndMaintenanceBeforeUpdate(t *testing.T) {
	t.Parallel()
	// Given a recorded restore that no update prepared.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.Backup(t)(t)
	recordRestore(t, deployment)

	// When
	output, err := deployment.EndMaintenance(t)

	// Then
	require.ErrorContains(t, err, "was restored, and amplop has not prepared it for use yet: run amplop migrate, then this command again")
	assert.Empty(t, output)
	assert.True(t, underMaintenance(t, deployment.StartCopy(t, servertest.CopyOptions{})))
}

// amplop end-maintenance needs the workflow tables, though it saves no job:
// without them it says so and ends nothing.
func TestEndMaintenanceNoWorkflowTables(t *testing.T) {
	t.Parallel()
	// Given a database without them.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	startMaintenance(t, deployment)
	_, err := deployment.DB.Exec(t.Context(), "DROP SCHEMA dbos CASCADE")
	require.NoError(t, err)

	// When
	output, err := deployment.EndMaintenance(t)

	// Then
	require.EqualError(t, err, "cannot open background work; run amplop migrate first")
	assert.Empty(t, output)
	assert.Equal(t, 1, savedRows(t, deployment, "SELECT count(*) FROM maintenance WHERE active"))
}

// amplop end-maintenance that cannot read the state fails, and does not say
// that there was nothing to end.
func TestEndMaintenanceStateUnread(t *testing.T) {
	t.Parallel()
	// Given a database without the state.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE maintenance RENAME TO gone")
	require.NoError(t, err)

	// When
	output, err := deployment.EndMaintenance(t)

	// Then
	require.ErrorContains(t, err, "lock maintenance")
	assert.Empty(t, output)
}

// amplop start-maintenance starts it beside a running copy and says so, and its
// event names nobody.
func TestStartMaintenance(t *testing.T) {
	t.Parallel()
	// Given a running copy.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	writers := noteWriters(t, deployment, "audit_events")

	// When the operator starts it.
	output, err := deployment.StartMaintenance(t)

	// Then
	require.NoError(t, err)
	assert.Equal(t, `Done. amplop is under maintenance: only administrators can use it, until
one of them ends maintenance in the app or you run amplop end-maintenance.
`, output)
	assert.Equal(t, "by-hand", readSessionMaintenance(t, api, deployment.Admin(t)).Reason)
	assert.Equal(t, []maintenanceEvent{{At: deployment.Clock.Now()}}, maintenanceEvents(t, deployment, maintenanceStarted))
	assert.Equal(t, []string{"amplop start-maintenance"}, writers())
}

// amplop start-maintenance under maintenance already, also a restore's, says
// that and changes nothing.
func TestStartMaintenanceAgain(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance after a restore.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startRestoreMaintenance(t, deployment)

	// When
	output, err := deployment.StartMaintenance(t)

	// Then
	require.NoError(t, err)
	assert.Equal(t, "amplop is already under maintenance. Nothing changed.\n", output)
	assert.Equal(t, "restore", readSessionMaintenance(t, api, deployment.Admin(t)).Reason)
	assert.Empty(t, maintenanceEvents(t, deployment, maintenanceStarted))
}

// amplop start-maintenance needs the workflow tables, though it saves no job:
// without them it says so and starts nothing.
func TestStartMaintenanceNoWorkflowTables(t *testing.T) {
	t.Parallel()
	// Given a database without them.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	_, err := deployment.DB.Exec(t.Context(), "DROP SCHEMA dbos CASCADE")
	require.NoError(t, err)

	// When
	output, err := deployment.StartMaintenance(t)

	// Then
	require.EqualError(t, err, "cannot open background work; run amplop migrate first")
	assert.Empty(t, output)
	assert.Zero(t, savedRows(t, deployment, "SELECT count(*) FROM maintenance WHERE active"))
}

// amplop start-maintenance that cannot read the state fails, and does not say
// that amplop is under maintenance.
func TestStartMaintenanceStateUnread(t *testing.T) {
	t.Parallel()
	// Given a database without the state.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE maintenance RENAME TO gone")
	require.NoError(t, err)

	// When
	output, err := deployment.StartMaintenance(t)

	// Then
	require.ErrorContains(t, err, "lock maintenance")
	assert.Empty(t, output)
}
