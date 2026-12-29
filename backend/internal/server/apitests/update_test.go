package apitests

import (
	"crypto/sha256"
	"encoding/base64"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
	"amplop/internal/server/servertest"
)

// olderVersion is the newest migration of a database that a copy still has
// to update, and nextFile the first file it then applies.
const (
	olderVersion = 8
	nextFile     = "00009_create_oldest_program.sql"
)

// holdUpdate keeps every copy's update of the deployment's database from
// recording a migration until the test ends.
func holdUpdate(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	// Goose reads its table, and waits to add a row to it.
	takeLocks(t, deployment, "LOCK TABLE goose_db_version IN SHARE MODE")
}

// waitForUpdate waits until a copy's update waits for what [holdUpdate]
// holds.
func waitForUpdate(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop migrate", "no copy's update waited")
}

// Copies started at once on a database of an older release update it and
// then serve. That no file is applied twice, however close the copies run, is
// held by package postgres's TestMigrateConcurrent.
func TestUpdateAtStart(t *testing.T) {
	t.Parallel()
	// Given a database of an older release.
	deployment := servertest.NewDeployment(t, servertest.Options{Version: olderVersion})

	// When two copies start on it at once.
	all := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.All})
	api := deployment.LaunchCopy(t, servertest.CopyOptions{})
	all.WaitReady(t)
	api.WaitReady(t)

	// Then
	assert.Equal(t, 1, strings.Count(deployment.Logs(), `msg="applied migration" file=`+nextFile))
	for _, c := range []*servertest.Copy{all, api} {
		assert.Contains(t, c.Logs(), `level=INFO msg="updating the database"`)
		assert.Contains(t, c.Logs(), `level=INFO msg="amplop is ready" duration=`)
		var setup struct{ Data struct{ Status string } }
		getJSON(t, deployment.Client, c.URL.JoinPath("/api/v0/setup").String(), http.StatusOK, &setup)
		assert.Equal(t, "unconfigured", setup.Data.Status)
	}
}

// A copy on a database without the workflow tables, as before a first start,
// makes them, and its log never holds the database password.
func TestUpdateMakesWorkflowTables(t *testing.T) {
	t.Parallel()
	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	_, err := deployment.DB.Exec(t.Context(), "DROP SCHEMA dbos CASCADE")
	require.NoError(t, err)

	// When a copy that runs jobs starts, which needs the tables to be ready.
	started := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})

	// Then
	var made bool
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT to_regclass('dbos.workflow_status') IS NOT NULL").Scan(&made))
	assert.True(t, made)
	assert.NotContains(t, started.Logs(), postgrestest.Password())
}

// While a copy updates the database, it says that it is alive and not
// ready, and that it did not handle any other request, so an operator's
// tools and clients wait for it instead of giving up. A refused write is
// logged at info.
// A page load under /api, e.g. Google sending a member back, gets a page
// that waits for the copy. A copy in the role worker, which has no
// other address, answers 404 there as it always does.
func TestUpdateAnswers(t *testing.T) {
	t.Parallel()
	const (
		notFound  = httpapi.ProblemPrefix + "not-found"
		updating  = httpapi.ProblemPrefix + "updating"
		callback  = "/api/v0/connected-accounts/google/callback"
		retryTime = "1" // the shortest Retry-After, notReadyRetry in infra/httpapi/updating.go
	)
	requests := map[string]struct {
		method, path string
		headers      map[string]string // over a fetch() call's
		unlisted     bool              // the contract lists no such answer
		// status and body, a part of the answer's, are an all or an api
		// copy's, and a worker's.
		status, workerStatus int
		body, workerBody     string
	}{
		"the health check": {
			method: http.MethodGet, path: "/api/v0/health",
			status: http.StatusOK, body: `{"data":{"status":"ok"}}`,
			workerStatus: http.StatusOK, workerBody: `{"data":{"status":"ok"}}`,
		},
		"the ready check": {
			method: http.MethodGet, path: "/api/v0/ready",
			status: http.StatusServiceUnavailable, body: updating,
			workerStatus: http.StatusServiceUnavailable, workerBody: updating,
		},
		"a read": {
			method: http.MethodGet, path: "/api/v0/sessions/current",
			status: http.StatusServiceUnavailable, body: updating,
			workerStatus: http.StatusNotFound, workerBody: notFound,
		},
		"a write": {
			method: http.MethodPost, path: "/api/v0/sessions",
			status: http.StatusServiceUnavailable, body: updating,
			workerStatus: http.StatusNotFound, workerBody: notFound,
		},
		"another site's write": {
			method: http.MethodPost, path: "/api/v0/sessions", headers: map[string]string{"Sec-Fetch-Site": "cross-site"},
			status: http.StatusForbidden, body: httpapi.ProblemPrefix + "cross-origin-request",
			workerStatus: http.StatusForbidden, workerBody: httpapi.ProblemPrefix + "cross-origin-request",
		},
		"the API's docs": {
			method: http.MethodGet, path: "/api/v0/docs",
			status: http.StatusServiceUnavailable, body: updating,
			workerStatus: http.StatusNotFound, workerBody: notFound,
		},
		"an image under /api": {
			method: http.MethodGet, path: callback, headers: map[string]string{"Sec-Fetch-Dest": httpapi.FetchDestImage},
			status: http.StatusServiceUnavailable, body: updating,
			workerStatus: http.StatusNotFound, workerBody: notFound,
		},
		"a page load under /api": {
			method: http.MethodGet, path: callback, headers: map[string]string{"Sec-Fetch-Dest": httpapi.FetchDestDocument},
			status: http.StatusServiceUnavailable, body: "<h1>amplop is starting or updating</h1>", unlisted: true,
			workerStatus: http.StatusNotFound, workerBody: notFound,
		},
	}
	for name, role := range everyRole {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a copy whose update waits.
			deployment := servertest.NewDeployment(t, servertest.Options{Version: olderVersion})
			holdUpdate(t, deployment)
			started := deployment.LaunchCopy(t, servertest.CopyOptions{Role: role})
			waitForUpdate(t, deployment)
			// The deployment's client holds each answer to the contract, which
			// lists neither the page nor a worker's 404 at an operation's address.
			plain := &http.Client{}
			t.Cleanup(plain.CloseIdleConnections)

			for name, c := range requests {
				t.Run(name, func(t *testing.T) {
					// When
					request, err := http.NewRequest(c.method, started.URL.JoinPath(c.path).String(), nil)
					require.NoError(t, err)
					request.Header.Set("Sec-Fetch-Site", "same-origin")
					for header, value := range c.headers {
						request.Header.Set(header, value)
					}
					client := deployment.Client
					if c.unlisted || role == servertest.Worker {
						client = plain
					}
					resp, err := client.Do(request)
					require.NoError(t, err)
					defer resp.Body.Close()
					body, err := io.ReadAll(resp.Body)
					require.NoError(t, err)

					// Then
					wantStatus, wantBody := c.status, c.body
					if role == servertest.Worker {
						wantStatus, wantBody = c.workerStatus, c.workerBody
					}
					assert.Equal(t, wantStatus, resp.StatusCode)
					assert.Contains(t, string(body), wantBody)
					if resp.StatusCode == http.StatusServiceUnavailable {
						assert.Equal(t, retryTime, resp.Header.Get(httpapi.RetryAfterHeader))
					}
					// No request a copy that is not ready refused is a failure in its
					// log. A GET told to wait has no line (TestRequestLogState in
					// infra/httpapi).
					told := c.method == http.MethodGet && (wantStatus == http.StatusOK || wantStatus == http.StatusServiceUnavailable)
					if !told {
						line := loggedRequest(t, started, resp.Header.Get("X-Request-ID"))
						assert.Contains(t, line, "level=INFO msg=request ")
					}
				})
			}
		})
	}
}

// loggedRequest returns the line c logged for the request with id, waiting
// for it: a request is logged after its answer is sent.
func loggedRequest(t *testing.T, c *servertest.Copy, id string) string {
	t.Helper()
	require.NotEmpty(t, id)
	var found string
	require.Eventually(t, func() bool {
		for line := range strings.Lines(c.Logs()) {
			if strings.Contains(line, " msg=request ") && strings.Contains(line, "request_id="+id) {
				found = line
				return true
			}
		}
		return false
	}, time.Minute, 5*time.Millisecond, "the request has no line")
	return found
}

// The page a page load gets while a copy updates may run its own script and
// ask the ready check, and nothing else, and it waits between two questions
// as long as Retry-After says. What the script does is held by the web's
// updating-page.browser.test.tsx.
func TestUpdatingPage(t *testing.T) {
	t.Parallel()
	// Given a copy whose update waits.
	deployment := servertest.NewDeployment(t, servertest.Options{Version: olderVersion})
	holdUpdate(t, deployment)
	started := deployment.LaunchCopy(t, servertest.CopyOptions{})
	waitForUpdate(t, deployment)

	// When a browser loads an address of the API as a page.
	request, err := http.NewRequest(http.MethodGet, started.URL.JoinPath("/api/v0/connected-accounts/google/callback").String(), nil)
	require.NoError(t, err)
	request.Header.Set("Sec-Fetch-Dest", httpapi.FetchDestDocument)
	client := &http.Client{}
	t.Cleanup(client.CloseIdleConnections)
	resp, err := client.Do(request)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)

	// Then
	assert.Equal(t, http.StatusServiceUnavailable, resp.StatusCode)
	assert.Equal(t, "text/html; charset=utf-8", resp.Header.Get("Content-Type"))
	assert.Equal(t, "no-store", resp.Header.Get("Cache-Control"))
	_, rest, _ := strings.Cut(string(body), "<script>")
	script, _, found := strings.Cut(rest, "</script>")
	require.True(t, found, "the page has no script")
	assert.Contains(t, script, "setTimeout(ask, "+resp.Header.Get(httpapi.RetryAfterHeader)+" * 1000)")
	for name, typ := range map[string]string{"updating": "updating", "stopping": "stopping", "notFound": "not-found"} {
		assert.Contains(t, script, "var "+name+` = "`+httpapi.ProblemPrefix+typ+`";`)
	}
	assert.NotContains(t, string(body), "{{")
	// A browser runs an inline script only when the policy holds the hash of
	// its exact text (CSP Level 3, "script-src").
	sum := sha256.Sum256([]byte(script))
	assert.Equal(t, "default-src 'none'; script-src 'sha256-"+base64.StdEncoding.EncodeToString(sum[:])+"'; "+
		"style-src 'unsafe-inline'; img-src 'self'; connect-src 'self'; "+
		"base-uri 'none'; form-action 'none'; frame-ancestors 'none'", resp.Header.Get("Content-Security-Policy"))
}

// A copy asked to stop while it updates the database stops at once and
// without an error, also with a stop delay, and leaves nothing of the
// migration it was applying.
func TestStopDuringUpdate(t *testing.T) {
	t.Parallel()
	// Given a copy with a stop delay, whose update waits.
	deployment := servertest.NewDeployment(t, servertest.Options{Version: olderVersion})
	holdUpdate(t, deployment)
	started := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.All, Settings: map[string]string{"AMPLOP_STOP_DELAY": "1h"}})
	waitForUpdate(t, deployment)

	// When
	started.Stop(t)

	// Then
	assert.Contains(t, started.Logs(), `level=INFO msg="stopped before amplop was ready" err=`)
	assert.NotContains(t, started.Logs(), "amplop is ready")
	assert.NotContains(t, started.Logs(), stopDelayLine)
	var applied bool
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT to_regclass('oldest_program') IS NOT NULL").Scan(&applied))
	assert.False(t, applied, "the migration was kept")
}

// A copy whose database goes silent while it updates it, neither answering nor
// refusing, still stops when it is asked to. This takes 15 seconds, for as long
// as pgx waits for a silent connection to close (v5.13.0, from its source).
func TestStopDuringSilentUpdate(t *testing.T) {
	t.Parallel()
	// Given a copy whose update waits for an answer that never comes.
	deployment := servertest.NewDeployment(t, servertest.Options{Version: olderVersion})
	holdUpdate(t, deployment)
	started := deployment.LaunchCopy(t, servertest.CopyOptions{})
	waitForUpdate(t, deployment)
	started.SilenceDatabase(t)

	// When
	started.Stop(t)

	// Then
	assert.Contains(t, started.Logs(), `level=INFO msg="stopped before amplop was ready" err=`)
}

// migrationLockID is the number of PostgreSQL's advisory lock that an update
// holds. Every release takes the same one, so it never changes.
const migrationLockID = 4097083626

// A copy with something to update that starts while another session holds the
// migration lock, e.g. a backup, says in its log that it waits. Once the lock
// is free, it updates the database and is ready. What it answers meanwhile is
// in [TestUpdateAnswers].
func TestUpdateWaitsForLock(t *testing.T) {
	t.Parallel()
	// Given a copy that waits.
	deployment := servertest.NewDeployment(t, servertest.Options{Version: olderVersion})
	holder := takeLocks(t, deployment, "SELECT pg_advisory_xact_lock_shared($1)", migrationLockID)
	started := deployment.LaunchCopy(t, servertest.CopyOptions{})
	require.Eventually(t, func() bool {
		return strings.Contains(started.Logs(), `level=INFO msg="waiting for the migration lock" held_by="a backup"`)
	}, time.Minute, 5*time.Millisecond, "the copy did not say that it waits")

	// When
	require.NoError(t, holder.Rollback(t.Context()))

	// Then
	started.WaitReady(t)
	assert.Contains(t, started.Logs(), `msg="applied migration" file=`+nextFile)
}

// A copy that loses its name's lock while it updates the database stops at
// once with [server.ErrLockLost]: another copy may take the name.
func TestNameLostDuringUpdate(t *testing.T) {
	t.Parallel()
	// Given a copy whose update waits.
	deployment := servertest.NewDeployment(t, servertest.Options{Version: olderVersion})
	holdUpdate(t, deployment)
	started := deployment.LaunchCopy(t, servertest.CopyOptions{Role: servertest.All})
	waitForUpdate(t, deployment)

	// When
	loseName(t, deployment, "worker")

	// Then
	require.ErrorIs(t, started.WaitExit(t), server.ErrLockLost)
}

// stopDelayLine is the message a copy logs as its stop delay begins.
const stopDelayLine = `msg="not ready from now on; stopping after the stop delay"`

// A copy waits for the stop delay its settings give, but one in the role
// worker, which no proxy sends requests, does not.
func TestStopDelay(t *testing.T) {
	t.Parallel()
	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	for name, role := range everyRole {
		t.Run(name, func(t *testing.T) {
			started := deployment.StartCopy(t, servertest.CopyOptions{Role: role, Settings: map[string]string{
				"AMPLOP_STOP_DELAY": "1ms", "AMPLOP_WORKER_NAME": "stop-delay-" + name,
			}})

			// When
			started.Stop(t)

			// Then
			if role == servertest.Worker {
				assert.NotContains(t, started.Logs(), stopDelayLine)
				return
			}
			assert.Contains(t, started.Logs(), "level=INFO "+stopDelayLine+" wait=1ms")
		})
	}
}

// A copy runs jobs through its stop delay, also one a request saves then.
func TestStopDelayJobs(t *testing.T) {
	t.Parallel()
	// Given a copy in a stop delay that does not end within the test.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	started := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All, Settings: map[string]string{"AMPLOP_STOP_DELAY": "1h"}})
	stopped := make(chan *failureRecorder, 1)
	go func() { stopped <- record(t, func(t testing.TB) { started.Stop(t) }) }()
	require.Eventually(t, func() bool { return strings.Contains(started.Logs(), stopDelayLine) }, time.Minute, 5*time.Millisecond, "the stop delay did not begin")

	// When a request saves a job.
	askResetLink(t, deployment, started, "kate@example.org")

	// Then the job runs to its end.
	deployment.WaitForJobs(t)
	assert.Equal(t, dbos.WorkflowStatusSuccess, runStatus(t, deployment, resetLinkWorkflow).Status)

	// Only a lost lock ends the delay early, here its name's, which fails the
	// stop.
	loseName(t, deployment, "worker")
	assert.Contains(t, postgrestest.Receive(t, stopped, "the copy went on").Messages(), server.ErrLockLost.Error())
}
