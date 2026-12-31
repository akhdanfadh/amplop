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

// startMaintenance puts the deployment under maintenance straight in its
// database, while a copy runs and members are signed in: a recorded restore,
// which [TestMaintenanceAfterRestore] holds, needs every copy stopped and
// signs everyone out.
func startMaintenance(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE maintenance SET active = true")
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

// sessionSaysMaintenance returns whether client's session on api says that
// amplop is under maintenance.
func sessionSaysMaintenance(t *testing.T, api *servertest.Copy, client *http.Client) bool {
	t.Helper()
	var current struct {
		Data struct {
			UnderMaintenance bool `json:"underMaintenance"`
		}
	}
	getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	return current.Data.UnderMaintenance
}

// maintenanceSave returns a request on api that saves maintenance with body.
func maintenanceSave(t *testing.T, api *servertest.Copy, body string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPut, api.URL.JoinPath(maintenancePath).String(), body)
}

// endBody returns the body of Save Maintenance that ends it with password.
func endBody(t *testing.T, password string) string {
	t.Helper()
	body, err := json.Marshal(map[string]any{"underMaintenance": false, "currentPassword": password})
	require.NoError(t, err)
	return string(body)
}

// endWithoutPassword is the body of Save Maintenance that ends it without a
// password.
const endWithoutPassword = `{"underMaintenance":false}`

// maintenanceEvent is an audit event of the end of maintenance.
type maintenanceEvent struct {
	Actor  *int64
	Target *int64
	At     time.Time
}

// maintenanceEvents returns the maintenance-ended events, oldest first.
func maintenanceEvents(t *testing.T, deployment *servertest.Deployment) []maintenanceEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT actor_user_id, target_user_id, occurred_at FROM audit_events WHERE action = 'maintenance-ended' ORDER BY id")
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
	assert.True(t, sessionSaysMaintenance(t, api, admin))

	// And once they ended it, the member does too.
	status, body = sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.False(t, underMaintenance(t, api))
	assert.False(t, sessionSaysMaintenance(t, api, admin))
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

// A member's session that exists under maintenance signs no one in, and works
// again after it; an administrator's goes on.
func TestMaintenanceSession(t *testing.T) {
	t.Parallel()
	// Given a member and an administrator signed in, and then maintenance, long
	// enough after that a request would save the session's last use.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	deployment.Clock.Advance(session.TouchInterval)
	before := newestSession(t, deployment, memberID(t, deployment, servertest.MemberEmail))
	startMaintenance(t, deployment)

	// When each asks who is signed in.
	refused := answerOf(t, member, currentRequest(t, api, http.MethodGet))
	saysMaintenance := sessionSaysMaintenance(t, api, admin)

	// Then the member is not, and a refused request is no use of the session.
	assertSessionRefused(t, refused)
	assert.Equal(t, before, newestSession(t, deployment, memberID(t, deployment, servertest.MemberEmail)))
	assert.True(t, saysMaintenance)

	// And after maintenance the member is.
	_, err := deployment.EndMaintenance(t)
	require.NoError(t, err)
	assert.False(t, sessionSaysMaintenance(t, api, member))
}

// Under maintenance no visitor registers, whatever registration's settings
// say, which stay as they are: a link sent before reads as registration that
// is closed, not as a link that no longer works.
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

	for name, request := range map[string]*http.Request{
		"a request for a link": linkRequest(t, api, "liam@example.org"),
		"a link sent before":   completionRequest(t, api, secret, "kate@example.org", memberPassword),
		"an unknown link":      completionRequest(t, api, base64.RawURLEncoding.EncodeToString(make([]byte, 32)), "kate@example.org", memberPassword),
	} {
		t.Run(name, func(t *testing.T) {
			// When a visitor sends it.
			status, body := sendRequest(t, deployment.Client, request)

			// Then registration is closed to them.
			require.Equal(t, http.StatusConflict, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, registrationClosedType, typ)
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
	assert.Equal(t, []maintenanceEvent{{Actor: &id, At: endedAt}}, maintenanceEvents(t, deployment))
	assert.Zero(t, countAttempts(t, deployment, signInAttempts))

	// And again, which needs no password.
	deployment.Clock.Advance(time.Minute)
	status, body = sendRequest(t, admin, maintenanceSave(t, api, endWithoutPassword))
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.Len(t, maintenanceEvents(t, deployment), 1)
}

// Ending maintenance is refused without the administrator's own password,
// whose wrong ones count toward the sign-in limits, to a member, and for
// anything but an end. A refusal changes and records nothing.
func TestMaintenanceEndRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// ended is whether maintenance had ended before.
		ended bool
		// earlier is how many wrong passwords were counted before.
		earlier           int
		body              string
		status            int
		problem, location string
		counted           int
	}{
		{"no password", false, 0, endWithoutPassword, http.StatusUnprocessableEntity, invalidPasswordType, "body.currentPassword", 0},
		{"an empty password", false, 0, endBody(t, ""), http.StatusUnprocessableEntity, invalidPasswordType, "body.currentPassword", 0},
		{"a wrong password", false, 0, endBody(t, "a wrong password"), http.StatusUnprocessableEntity, invalidPasswordType, "body.currentPassword", 1},
		{"a wrong password without maintenance", true, 0, endBody(t, "a wrong password"), http.StatusUnprocessableEntity, invalidPasswordType, "body.currentPassword", 1},
		{"the right password after too many wrong ones", false, pairFailures, endBody(t, servertest.AdminPassword), http.StatusTooManyRequests, signInThrottledType, "", 0},
		{"a start", false, 0, `{"underMaintenance":true}`, http.StatusUnprocessableEntity, validationType, "body.underMaintenance", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			if !c.ended {
				startMaintenance(t, deployment)
			}
			if c.earlier > 0 {
				saveSignInFailures(t, deployment, servertest.AdminEmail, visitorClient, c.earlier, deployment.Clock.Now())
			}

			// When an administrator sends c.body.
			status, body := sendRequest(t, deployment.Admin(t), maintenanceSave(t, api, c.body))

			// Then
			require.Equal(t, c.status, status, "body: %s", body)
			typ, location := problemOf(t, body)
			assert.Equal(t, c.problem, typ)
			assert.Equal(t, c.location, location)
			assert.Equal(t, !c.ended, underMaintenance(t, api))
			assert.Empty(t, maintenanceEvents(t, deployment))
			assert.Equal(t, c.earlier+c.counted, countAttempts(t, deployment, signInAttempts))
		})
	}

	t.Run("a member", func(t *testing.T) {
		t.Parallel()
		// Given a signed-in member, without maintenance, which would end their
		// session.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})

		// When they end it.
		status, body := sendRequest(t, deployment.Member(t), maintenanceSave(t, api, endBody(t, servertest.MemberPassword)))

		// Then
		require.Equal(t, http.StatusForbidden, status, "body: %s", body)
		typ, _ := problemOf(t, body)
		assert.Equal(t, "/api/v0/problems/forbidden", typ)
	})
}

// An end waits for whoever holds the state, and then decides from what that
// one left.
func TestMaintenanceEndWaits(t *testing.T) {
	t.Parallel()

	// The second of two finds that maintenance has ended, so it answers the
	// same and records nothing.
	t.Run("two at once", func(t *testing.T) {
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
		assert.Len(t, maintenanceEvents(t, deployment), 1)
	})

	// Maintenance that starts meanwhile needs the password, though there was
	// none when the request came.
	t.Run("started meanwhile", func(t *testing.T) {
		t.Parallel()
		// Given an end without a password that waits for a start.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		holder := takeLocks(t, deployment, "UPDATE maintenance SET active = true")
		var got awayAnswer
		ended := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, deployment.Admin(t), maintenanceSave(t, api, endWithoutPassword)),
			"the end did not wait for the state")

		// When the start is saved.
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, ended, "the end did not end"))

		// Then
		require.Equal(t, http.StatusUnprocessableEntity, got.status, "body: %s", got.body)
		typ, _ := problemOf(t, got.body)
		assert.Equal(t, invalidPasswordType, typ)
		assert.True(t, underMaintenance(t, api))
	})
}

// An end that cannot be saved whole, its event included, answers 500, and
// changes and records nothing. The log names the write that failed.
func TestMaintenanceEndRollsBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, trigger, logged string }{
		{"state not saved", "CREATE TRIGGER refuse_write BEFORE UPDATE ON maintenance FOR EACH ROW EXECUTE FUNCTION refuse_write()", "save maintenance: "},
		{"event not recorded", "CREATE TRIGGER refuse_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_write()", "record maintenance: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a database that refuses the write.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			startMaintenance(t, deployment)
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
			assert.Empty(t, maintenanceEvents(t, deployment))
		})
	}
}

// A start that can't put a restored database under maintenance fails with the
// cause and serves nobody, and the restore stays recorded for the next start.
func TestMaintenanceNotStarted(t *testing.T) {
	t.Parallel()
	// Given a recorded restore, whose database refuses to save maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	deployment.Backup(t)(t)
	recordRestore(t, deployment)
	_, err := deployment.DB.Exec(t.Context(), refuseWrites+"CREATE TRIGGER refuse_write BEFORE UPDATE ON maintenance FOR EACH ROW EXECUTE FUNCTION refuse_write()")
	require.NoError(t, err)

	// When
	err = deployment.LaunchCopy(t, servertest.CopyOptions{}).WaitExit(t)

	// Then
	require.ErrorContains(t, err, "prepare the restored database: ")
	require.ErrorContains(t, err, "write refused")
	assert.Equal(t, 1, savedRows(t, deployment, "SELECT count(*) FROM recorded_restore"))
}

// amplop end-maintenance ends it beside a running copy, asks nothing, and says
// so, and its event names nobody; without maintenance it says that and changes
// nothing.
func TestEndMaintenance(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startMaintenance(t, deployment)
	writers := noteWriters(t, deployment, "audit_events")

	// When the operator ends it.
	output, err := deployment.EndMaintenance(t)

	// Then
	require.NoError(t, err)
	assert.Equal(t, `Done. Maintenance has ended, and everyone can use amplop again.

Members, registration, and system email are as they were when the backup
was made: check them in the app.
`, output)
	assert.False(t, underMaintenance(t, api))
	assert.Equal(t, []maintenanceEvent{{At: deployment.Clock.Now()}}, maintenanceEvents(t, deployment))
	assert.Equal(t, []string{"amplop end-maintenance"}, writers())

	// And again
	output, err = deployment.EndMaintenance(t)
	require.NoError(t, err)
	assert.Equal(t, "amplop is not under maintenance. Nothing changed.\n", output)
	assert.Len(t, maintenanceEvents(t, deployment), 1)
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
