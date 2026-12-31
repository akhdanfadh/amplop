package apitests

import (
	"net/http"
	"testing"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// attemptRequest is a request that counts an attempt, ready to be sent.
type attemptRequest struct {
	deployment *servertest.Deployment
	api        *servertest.Copy
	client     *http.Client
	request    *http.Request
}

// A request whose attempt cannot be counted or saved is refused as a server
// error, never let through uncounted. The answer hides why, and the log names
// the limit.
func TestAttemptsUnavailable(t *testing.T) {
	t.Parallel()
	signIn := func(t *testing.T) attemptRequest {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		return attemptRequest{deployment, api, deployment.Client, signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)}
	}
	code := func(t *testing.T) attemptRequest {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := servertest.NewClient(t)
		startCodeSignIn(t, api, client, servertest.AdminEmail)
		return attemptRequest{deployment, api, client, codeRequest(t, api, deployment.AdminCode(t))}
	}
	registration := func(t *testing.T) attemptRequest {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		openRegistration(t, api, deployment.Admin(t))
		return attemptRequest{deployment, api, deployment.Client, linkRequest(t, api, "visitor@example.org")}
	}
	registrationClose := func(t *testing.T) attemptRequest {
		r := registration(t)
		saveRegistrationAttempts(t, r.deployment, 1, "visitor@example.org", r.deployment.Clock.Now())
		return attemptRequest{r.deployment, r.api, r.deployment.Admin(t), settingsSave(t, r.api, closeBody)}
	}
	reset := func(t *testing.T) attemptRequest {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		return attemptRequest{deployment, api, deployment.Client, resetRequest(t, api, servertest.MemberEmail)}
	}
	verification := func(t *testing.T) attemptRequest {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		return attemptRequest{deployment, api, deployment.Admin(t), verificationRequest(t, api)}
	}
	send := func(t *testing.T) attemptRequest {
		deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		member := deployment.Member(t)
		account := connectGmail(t, deployment, api, member)
		request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(sendPath).String(), draftBody(account, "Lunch"))
		request.Header.Set("Idempotency-Key", uuid.New().String())
		return attemptRequest{deployment, api, member, request}
	}
	sendAgain := func(t *testing.T) attemptRequest {
		r := send(t)
		sent := answerOf(t, r.client, r.request)
		require.Equal(t, http.StatusCreated, sent.status, "body: %s", sent.body)
		_, err := r.deployment.DB.Exec(t.Context(), "UPDATE outgoing_messages SET status = 'failed', failure = 'gave-up'")
		require.NoError(t, err)
		r.request = jsonRequest(t, http.MethodPost, r.api.URL.JoinPath(sendAgainPath(outgoingOf(t, sent.body).ID)).String(), "")
		return r
	}
	testMessage := func(t *testing.T) attemptRequest {
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		return attemptRequest{deployment, api, deployment.Admin(t), testMessageRequest(t, api, "kate@example.org")}
	}
	for _, c := range []struct {
		name  string
		start func(t *testing.T) attemptRequest
		fault string // what the database is made to do
		want  string // what the log names
	}{
		{"sign-in, not counted", signIn, loseAttempts, "list sign-in attempts: "},
		{"two-factor code, not counted", code, loseAttempts, "list totp attempts: "},
		{"registration, not counted", registration, loseAttempts, "list registration attempts: "},
		{"registration, not saved", registration, refuseWrites + registrationRequests.refuseSave(), "insert registration attempt: "},
		{"registration's close, not deleted", registrationClose, refuseWrites + registrationRequests.refuseDelete(), "delete registration attempts: "},
		{"password reset, not counted", reset, loseAttempts, "list reset-request attempts: "},
		{"password reset, not saved", reset, refuseWrites + resetRequests.refuseSave(), "insert reset-request attempt: "},
		{"verification link, not counted", verification, loseAttempts, "list verification-link attempts: "},
		{"send, not counted", send, loseAttempts, "list send attempts: "},
		{"send again, not counted", sendAgain, loseAttempts, "list send attempts: "},
		{"test message, not counted", testMessage, loseAttempts, "list test-message attempts: "},
		{"test message, not saved", testMessage, refuseWrites + testMessageAttempts.refuseSave(), "insert test-message attempt: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a request, and a database with c's fault.
			r := c.start(t)
			_, err := r.deployment.DB.Exec(t.Context(), c.fault)
			require.NoError(t, err)

			// When it is sent.
			got := answerOf(t, r.client, servertest.ExpectStatus(r.request, http.StatusInternalServerError))

			// Then it is a server error, whose cause is in the log alone.
			require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
			assert.NotContains(t, string(got.body), "attempt")
			assert.Contains(t, r.api.Logs(), c.want)
		})
	}
}

// A reset link that cannot be counted is not saved or mailed, and its job
// ends in an error that names the limit.
func TestAttemptsUnavailableToLinkJob(t *testing.T) {
	t.Parallel()
	// Given a member's request for a link, saved while no worker ran, and a
	// database that then lost the attempts.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	askResetLink(t, deployment, api, servertest.MemberEmail)
	_, err := deployment.DB.Exec(t.Context(), loseAttempts)
	require.NoError(t, err)

	// When a worker runs its job.
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	deployment.WaitForJobs(t, resetLinkWorkflow)

	// Then the job fails, and nothing is saved or sent.
	require.ErrorContains(t, failedRun(t, deployment, resetLinkWorkflow).Error, "list reset-link attempts: ")
	assert.Empty(t, resetLinkRows(t, deployment))
	assert.Empty(t, mailServer.Messages())
}

// A request that cannot take its limit's lock is refused as a server error
// too: without the lock, requests sent at once could pass the limit together.
func TestAttemptLockUnavailable(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		lock string // the statement that holds the limit's lock
		args []any
		// request returns the browser and the request that needs the lock.
		request func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) (*http.Client, *http.Request)
		want    string // what the log names
	}{
		{"registration", lockRegistrationAttempts, nil, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) (*http.Client, *http.Request) {
			return deployment.Client, linkRequest(t, api, "visitor@example.org")
		}, "lock registration attempts: "},
		{"registration's close", lockRegistrationAttempts, nil, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) (*http.Client, *http.Request) {
			return deployment.Admin(t), settingsSave(t, api, closeBody)
		}, "lock registration attempts: "},
		{"password reset", lockResetClient, []any{visitorClient}, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) (*http.Client, *http.Request) {
			return deployment.Client, resetRequest(t, api, servertest.MemberEmail)
		}, "lock reset-request attempts: "},
		{"test message", lockTestMessages, nil, func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) (*http.Client, *http.Request) {
			return deployment.Admin(t), testMessageRequest(t, api, "kate@example.org")
		}, "lock test-message attempts: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given open registration, and a request that waits for its limit's
			// lock, which a transaction holds until the test ends.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			openRegistration(t, api, deployment.Admin(t))
			client, request := c.request(t, deployment, api)
			takeLocks(t, deployment, c.lock, c.args...)
			var got awayAnswer
			sent := postgrestest.Blocked(t, deployment.DB,
				sendInto(&got, client, servertest.ExpectStatus(request, http.StatusInternalServerError)), "the request did not wait for the limit's lock")

			// When PostgreSQL ends the wait.
			_, err := deployment.DB.Exec(t.Context(), `SELECT pg_cancel_backend(pid) FROM pg_stat_activity
				WHERE datname = current_database() AND wait_event_type = 'Lock' AND backend_type = 'client backend'`)
			require.NoError(t, err)
			require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

			// Then it is a server error, whose cause is in the log alone.
			require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
			assert.NotContains(t, string(got.body), "lock")
			assert.Contains(t, api.Logs(), c.want)
		})
	}
}
