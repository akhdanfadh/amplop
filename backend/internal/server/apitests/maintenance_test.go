package apitests

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

const (
	maintenancePath     = "/api/v0/maintenance"
	invalidPasswordType = "/api/v0/problems/invalid-password"
)

// startMaintenance puts the deployment under maintenance straight in its
// database, while a copy runs and members are signed in: a recorded restore
// needs every copy stopped and signs everyone out.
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
