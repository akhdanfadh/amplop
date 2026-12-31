package apitests

import (
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// visitorAvailability returns whether api tells a visitor that
// registration is open.
func visitorAvailability(t *testing.T, api *servertest.Copy) bool {
	t.Helper()
	var answer struct{ Data struct{ Open bool } }
	getJSON(t, servertest.NewClient(t), api.URL.JoinPath("/api/v0/registration").String(), http.StatusOK, &answer)
	return answer.Data.Open
}

// An administrator opens registration once system email passed a test,
// and closes it at any time; each change is recorded. New system email
// settings pause an open registration until a test passes, and a close
// deletes every attempt and link.
func TestRegistrationSettings(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	id := adminID(t, deployment)
	events := registrationEvents(t, deployment)

	// Registration starts closed, only an administrator reads or saves its
	// settings, and a body without a boolean is refused.
	assert.Equal(t, adminRegistration{Status: "closed", AllowedActions: []string{"close"}}, readRegistration(t, api, admin))
	assert.False(t, visitorAvailability(t, api))
	member := deployment.Member(t)
	for _, request := range []*http.Request{
		jsonRequest(t, http.MethodGet, api.URL.JoinPath(registrationSettingsPath).String(), ""),
		settingsSave(t, api, openBody),
	} {
		status, answer := sendRequest(t, member, request)
		require.Equal(t, http.StatusForbidden, status, "body: %s", answer)
	}
	for _, body := range []string{`{}`, `{"open":"yes"}`} {
		status, answer := sendRequest(t, admin, settingsSave(t, api, body))
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", answer)
	}

	// Untested settings refuse an open.
	useMailServer(t, api, admin)
	status, body := sendRequest(t, admin, settingsSave(t, api, openBody))
	require.Equal(t, http.StatusConflict, status, "body: %s", body)
	problemType, _ := problemOf(t, body)
	assert.Equal(t, systemEmailNotTestedType, problemType)
	assert.Equal(t, adminRegistration{Status: "closed", AllowedActions: []string{"close"}}, readRegistration(t, api, admin))

	// A test that passes allows it, and opening keeps what was saved.
	status, body = sendRequest(t, admin, testMessageRequest(t, api, servertest.AdminEmail))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.Equal(t, adminRegistration{Status: "closed", SystemEmailTested: true, AllowedActions: []string{"open", "close"}}, readRegistration(t, api, admin))
	saveRegistrationAttempts(t, deployment, 1, "other@example.org", deployment.Clock.Now())
	deployment.Clock.Advance(time.Minute)
	openedAt := deployment.Clock.Now()
	status, body = sendRequest(t, admin, settingsSave(t, api, openBody))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.Equal(t, adminRegistration{Status: "open", SystemEmailTested: true, AllowedActions: []string{"open", "close"}}, savedRegistration(t, body))
	assert.True(t, visitorAvailability(t, api))
	assert.Len(t, registrationAttempts(t, deployment), 1)

	// New settings pause it, and a test that passes resumes it.
	mailServer := pauseRegistration(t, api, admin)
	assert.Equal(t, adminRegistration{Status: "paused", AllowedActions: []string{"close"}}, readRegistration(t, api, admin))
	assert.False(t, visitorAvailability(t, api))
	status, body = sendRequest(t, admin, testMessageRequest(t, api, servertest.AdminEmail))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.Equal(t, "open", readRegistration(t, api, admin).Status)
	assert.True(t, visitorAvailability(t, api))

	// A close deletes every attempt and link, and leaves other tables' rows.
	sendLink(t, deployment, api, mailServer, "visitor@example.org")
	requestLink(t, api, admin)
	deployment.Clock.Advance(time.Minute)
	closedAt := deployment.Clock.Now()
	status, body = sendRequest(t, admin, settingsSave(t, api, closeBody))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.Equal(t, adminRegistration{Status: "closed", SystemEmailTested: true, AllowedActions: []string{"open", "close"}}, savedRegistration(t, body))
	assert.False(t, visitorAvailability(t, api))
	assert.Empty(t, registrationAttempts(t, deployment))
	assert.Empty(t, registrationLinks(t, deployment))
	assert.Len(t, savedLinks(t, deployment), 1)

	// Closing needs no tested settings, so an administrator can always stop
	// a paused registration.
	status, body = sendRequest(t, admin, settingsSave(t, api, openBody))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	pauseRegistration(t, api, admin)
	status, body = sendRequest(t, admin, settingsSave(t, api, closeBody))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.Equal(t, adminRegistration{Status: "closed", AllowedActions: []string{"close"}}, savedRegistration(t, body))

	// Each change is recorded with its administrator and time; the refused
	// open is not.
	now := deployment.Clock.Now()
	assert.Equal(t, []registrationEvent{
		{Action: "registration-opened", Actor: &id, At: openedAt},
		{Action: "registration-closed", Actor: &id, At: closedAt},
		{Action: "registration-opened", Actor: &id, At: now},
		{Action: "registration-closed", Actor: &id, At: now},
	}, registrationEvents(t, deployment)[len(events):])
}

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

// Opening registration asks for the administrator's password, in every state,
// and checks it before the settings' own rule. A refused save changes nothing,
// is not audited, and only a wrong password counts as a failed sign-in.
func TestRegistrationOpenPassword(t *testing.T) {
	t.Parallel()
	const wrong = `{"open":true,"currentPassword":"a wrong password"}`
	const leftOut = `{"open":true}`
	tested := func(t *testing.T, api *servertest.Copy, admin *http.Client) { testedMailServer(t, api, admin) }
	untested := func(t *testing.T, api *servertest.Copy, admin *http.Client) { useMailServer(t, api, admin) }
	open := func(t *testing.T, api *servertest.Copy, admin *http.Client) { openRegistration(t, api, admin) }
	paused := func(t *testing.T, api *servertest.Copy, admin *http.Client) {
		openRegistration(t, api, admin)
		pauseRegistration(t, api, admin)
	}
	for _, c := range []struct {
		name  string
		given func(*testing.T, *servertest.Copy, *http.Client)
		body  string
		// failures is how many sign-ins failed before for the
		// administrator's email from this client, and counted how many the
		// save adds.
		failures, counted int
		// problem is the refusal, or empty where registration opens.
		problem string
	}{
		{"right: opened", tested, openBody, 0, 0, ""},
		{"wrong: refused", tested, wrong, 0, 1, wrongPasswordProblem},
		{"left out: refused", tested, leftOut, 0, 0, wrongPasswordProblem},
		{"null: refused", tested, `{"open":true,"currentPassword":null}`, 0, 0, wrongPasswordProblem},
		{"empty: refused", tested, `{"open":true,"currentPassword":""}`, 0, 0, wrongPasswordProblem},
		{"right, after too many failures: refused", tested, openBody, pairFailures, 0, passwordThrottledProblem},
		{"wrong, with untested system email: the password is refused", untested, wrong, 0, 1, wrongPasswordProblem},
		{"wrong, while open: refused", open, wrong, 0, 1, wrongPasswordProblem},
		{"left out, while open: refused", open, leftOut, 0, 0, wrongPasswordProblem},
		{"wrong, while paused: refused", paused, wrong, 0, 1, wrongPasswordProblem},
		{"left out, while paused: refused", paused, leftOut, 0, 0, wrongPasswordProblem},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
			admin := deployment.Admin(t)
			c.given(t, api, admin)
			saveSignInFailures(t, deployment, servertest.AdminEmail, visitorClient, c.failures, deployment.Clock.Now())
			before, events := readRegistration(t, api, admin), auditEventCount(t, deployment)

			// When
			got := answerOf(t, admin, settingsSave(t, api, c.body))

			// Then
			assert.Len(t, signInFailures(t, deployment), c.failures+c.counted)
			if c.problem == "" {
				require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
				assert.Equal(t, "open", readRegistration(t, api, admin).Status)
				return
			}
			assertProblem(t, c.problem, got)
			assert.Equal(t, before, readRegistration(t, api, admin))
			assert.Equal(t, events, auditEventCount(t, deployment))
		})
	}
}

// Closing registration does not read a password: one that is wrong stops no
// close and is not counted, nor do too many wrong ones before it.
func TestRegistrationCloseIgnoresPassword(t *testing.T) {
	t.Parallel()
	for name, failures := range map[string]int{"wrong": 0, "wrong, after too many failures": pairFailures} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
			admin := deployment.Admin(t)
			openRegistration(t, api, admin)
			saveSignInFailures(t, deployment, servertest.AdminEmail, visitorClient, failures, deployment.Clock.Now())

			// When
			got := answerOf(t, admin, settingsSave(t, api, `{"open":false,"currentPassword":"a wrong password"}`))

			// Then
			require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
			assert.Equal(t, "closed", readRegistration(t, api, admin).Status)
			assert.Len(t, signInFailures(t, deployment), failures)
		})
	}
}

// A save waits for the saves and requests ahead of it and judges the
// state it finds then; a close deletes what a request in progress saved.
func TestRegistrationSettingsWaits(t *testing.T) {
	t.Parallel()

	// An open that waits for another open, which holds the lock every save
	// takes first, finds registration open, so it records nothing.
	t.Run("open meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		testedMailServer(t, api, admin)
		events := registrationEvents(t, deployment)
		holder := takeLocks(t, deployment, lockRegistrationAttempts)
		_, err := holder.Exec(t.Context(), "UPDATE registration SET open = true")
		require.NoError(t, err)
		request := settingsSave(t, api, openBody)

		var got awayAnswer
		saved := postgrestest.Blocked(t, deployment.DB, sendInto(&got, admin, request), "the save did not wait for the lock every save takes first")
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, saved, "the save did not end"))

		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.Equal(t, "open", savedRegistration(t, got.body).Status)
		assert.Equal(t, events, registrationEvents(t, deployment))
	})

	// A request holding the lock every request shares has saved a link; the
	// close waits for it, so no link outlives the close.
	t.Run("close after a request", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := deployment.Admin(t)
		openRegistration(t, api, admin)
		holder := takeLocks(t, deployment, lockRegistrationAttempts)
		_, err := holder.Exec(t.Context(), `INSERT INTO transient.registration_links (token_hash, email, created_at, expires_at)
			VALUES (decode('01', 'hex'), 'visitor@example.org', $1, $1::timestamptz + interval '1 day')`, deployment.Clock.Now())
		require.NoError(t, err)
		request := settingsSave(t, api, closeBody)

		var got awayAnswer
		saved := postgrestest.Blocked(t, deployment.DB, sendInto(&got, admin, request), "the close did not wait for the request")
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, saved, "the close did not end"))

		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.Equal(t, "closed", savedRegistration(t, got.body).Status)
		assert.Empty(t, registrationLinks(t, deployment))
	})
}

// A save refused at its last write or at commit is a fixed 500 and leaves
// the state, the attempts, the links and the events as they were.
func TestRegistrationSettingsRollsBack(t *testing.T) {
	t.Parallel()
	const refuse = `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`

	// An open's last write records the event, after it saved the state.
	for _, c := range []struct{ name, trigger string }{
		{"open: event not recorded", "CREATE TRIGGER refuse_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
		{"open: commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON audit_events DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			testedMailServer(t, api, admin)
			events := registrationEvents(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			status, body := sendRequest(t, admin, servertest.ExpectStatus(settingsSave(t, api, openBody), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused")
			assert.Equal(t, "closed", readRegistration(t, api, admin).Status)
			assert.Equal(t, events, registrationEvents(t, deployment))
		})
	}

	// A close's last write deletes the links, after it saved the state,
	// recorded the event and deleted the attempts.
	for _, c := range []struct{ name, trigger string }{
		{"close: links not deleted", "CREATE TRIGGER refuse_write BEFORE DELETE ON transient.registration_links FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
		{"close: commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER DELETE ON transient.registration_links DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			mailServer := openRegistration(t, api, admin)
			// One link, so the delete has a row to fire the trigger.
			sendLink(t, deployment, api, mailServer, "visitor@example.org")
			events := registrationEvents(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			status, body := sendRequest(t, admin, servertest.ExpectStatus(settingsSave(t, api, closeBody), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused")
			assert.Equal(t, "open", readRegistration(t, api, admin).Status)
			assert.Len(t, registrationAttempts(t, deployment), 1)
			assert.Len(t, registrationLinks(t, deployment), 1)
			assert.Equal(t, events, registrationEvents(t, deployment))
		})
	}
}
