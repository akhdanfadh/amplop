package apitests

import (
	"net/http"
	"strconv"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// Two API copies launched at once share the deployment's database, each
// with settings of its own: an administrator set up through the copy with
// a setup token signs in through the copy without one. Stopping the first
// copy leaves the second answering.
func TestTwoCopies(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	token := "a-setup-token-of-at-least-32-characters"
	first := deployment.LaunchCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_SETUP_TOKEN": token}})
	second := deployment.LaunchCopy(t, servertest.CopyOptions{})
	first.WaitReady(t)
	second.WaitReady(t)
	setup := map[string]string{}
	for name, c := range map[string]*servertest.Copy{"first": first, "second": second} {
		var status struct{ Data struct{ Status string } }
		getJSON(t, deployment.Client, c.URL.JoinPath("/api/v0/setup").String(), http.StatusOK, &status)
		setup[name] = status.Data.Status
	}
	setUp := post(t, deployment.Client, first.URL.JoinPath("/api/v0/setup").String(),
		`{"token":"`+token+`","email":"root@example.com","password":"correct horse battery staple"}`)
	require.Equal(t, http.StatusCreated, setUp.StatusCode)

	admin := servertest.NewClient(t)
	signIn := post(t, admin, second.URL.JoinPath("/api/v0/sessions").String(),
		`{"email":"root@example.com","password":"correct horse battery staple"}`)

	first.Stop(t)
	resp, err := admin.Get(second.URL.JoinPath("/api/v0/health").String())
	require.NoError(t, err)

	assert.Equal(t, map[string]string{"first": "open", "second": "unconfigured"}, setup)
	assert.Equal(t, http.StatusCreated, signIn.StatusCode)
	assert.Equal(t, http.StatusOK, readAnswer(t, resp).StatusCode)
}

// [servertest.Deployment.LaunchCopy] returns before the copy answers: here
// while the copy's start waits for the users table, which the test holds.
func TestLaunchCopy(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	holder := takeLocks(t, deployment, "LOCK TABLE users IN ACCESS EXCLUSIVE MODE")

	// A setup token makes an API copy read the setup state at its start.
	api := deployment.LaunchCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_SETUP_TOKEN": "a-setup-token-of-at-least-32-characters"}})

	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the copy's start did not wait for the users table")
	require.NoError(t, holder.Rollback(t.Context()))
	api.WaitReady(t)
}

// A copy whose run ends by itself, here one that runs jobs, whose object
// store does not answer, gives the run's error: [servertest.Copy.WaitExit]
// returns it, [servertest.Deployment.StartCopy] fails the test with it,
// and a copy that ended so, unwaited for, fails the test when the test
// ends.
func TestCopyExit(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	storeDown := servertest.CopyOptions{Role: servertest.All, Settings: map[string]string{"AMPLOP_S3_ENDPOINT": "http://127.0.0.1:1"}}

	err := deployment.LaunchCopy(t, storeDown).WaitExit(t)
	started := record(t, func(t testing.TB) { deployment.StartCopy(t, storeDown) })
	var unwaited *failureRecorder
	t.Run("unwaited", func(t *testing.T) {
		unwaited = &failureRecorder{TB: t}
		left := deployment.LaunchCopy(unwaited, storeDown)
		// The run closes its listener as it returns, which fails a request
		// waiting there.
		resp, err := http.Get(left.URL.String())
		if err == nil {
			resp.Body.Close()
		}
		require.Error(t, err, "the copy answered with its object store down")
	})

	require.Error(t, err)
	assert.Contains(t, started.Messages(), `copy 2 (all "worker", http://`)
	assert.Contains(t, started.Messages(), "stopped before it answered: "+err.Error())
	assert.Contains(t, unwaited.Messages(), `copy 3 (all "worker", http://`)
	assert.Contains(t, unwaited.Messages(), "stopped by itself: "+err.Error())
}

// A copy started before amplop migrate created the workflow tables stops
// with an error that names their version, and neither the error nor the
// copy's log holds the database password.
func TestCopyUnmigrated(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	_, err := deployment.DB.Exec(t.Context(), "DROP SCHEMA dbos CASCADE")
	require.NoError(t, err)
	started := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.All})

	err = started.WaitExit(t)

	require.ErrorContains(t, err, "is at schema version 0")
	assert.NotContains(t, err.Error(), postgrestest.Password())
	assert.NotContains(t, started.Logs(), postgrestest.Password())
}

// A crash cuts an API copy off from PostgreSQL before it stops: a write
// waiting for a row the test holds is not saved once the row is let go.
func TestCopyCrash(t *testing.T) {
	t.Parallel()

	// Given an administrator's deactivation of the member, waiting for the
	// member's row, which the test holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	var member int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT id FROM users WHERE email = $1", servertest.MemberEmail).Scan(&member))
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE id = $1 FOR UPDATE", member)
	// The crash cuts the request's query, so an answer, if one comes, is a
	// 500.
	request, err := http.NewRequest(http.MethodPost, api.URL.JoinPath("/api/v0/members", strconv.FormatInt(member, 10), "deactivate").String(), nil)
	require.NoError(t, err)
	request = servertest.ExpectStatus(request, http.StatusInternalServerError)
	answered := make(chan error, 1)
	go func() {
		resp, err := admin.Do(request)
		if err == nil {
			resp.Body.Close()
		}
		answered <- err
	}()
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the deactivation did not wait for the member's row")

	// When the copy crashes, and the row is let go.
	api.Crash(t)
	// The client gets a 500 or a broken connection: only the row says
	// whether the write was saved.
	_ = postgrestest.Receive(t, answered, "the deactivation got no answer")
	require.NoError(t, holder.Rollback(t.Context()))

	// Then the member is still active.
	var deactivated bool
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT deactivated_at IS NOT NULL FROM users WHERE id = $1", member).Scan(&deactivated))
	assert.False(t, deactivated, "the write waiting at the crash was saved")
}

// The database URL and password, the encryption keys, and the public URL
// stay the kit's: every copy runs on the deployment's database, and the
// template's secrets and links depend on the keys and the public URL.
func TestSettingsKept(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	// Valid values amplop would take.
	settings := map[string]string{
		"AMPLOP_DATABASE_URL":      "postgres://amplop@127.0.0.1:1/amplop",
		"AMPLOP_DATABASE_PASSWORD": "amplop",
		"AMPLOP_ENCRYPTION_KEYS":   "1:AgICAgICAgICAgICAgICAgICAgICAgICAgICAgICAgI=",
		"AMPLOP_PUBLIC_URL":        "https://other.example.com",
	}
	for name, value := range settings {
		t.Run(name, func(t *testing.T) {
			check := record(t, func(t testing.TB) {
				deployment.LaunchCopy(t, servertest.CopyOptions{Settings: map[string]string{name: value}})
			})

			assert.True(t, check.Failed(), "LaunchCopy took %s", name)
			assert.Contains(t, check.Messages(), name)
		})
	}
}
