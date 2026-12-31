package server

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/hashicorp/go-gatedio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// held says how a job's saved names and shapes are held.
type held string

const (
	// Nothing starts the job again, so a test resumes a run an older
	// build left.
	resumed held = "resumed"
	// A schedule or a sweep starts the job again, so a test compares its
	// saved names and shapes with literal text.
	compared held = "compared"
)

// restored says what a restore does to a job's runs that a stopped worker left
// pending.
type restored string

const (
	// Any worker goes on with the run, from its first unfinished step.
	goesOn restored = "goes on"
	// The run is cancelled, as what it was for is out of date.
	cancelled restored = "cancelled"
	// The run has a deduplication ID, so it is cancelled, and the job's
	// schedule saves it again.
	savedAgain restored = "saved again"
)

// mountedJob is what must hold for a job's saved runs.
type mountedJob struct {
	held     held
	restored restored
}

// mountedJobs lists every job a copy registers, by the name DBOS saves its
// runs under.
var mountedJobs = map[string]mountedJob{
	"amplop.password-reset-link":        {resumed, cancelled},
	"amplop.password-changed-notice":    {resumed, goesOn},
	"amplop.recovery-notice":            {resumed, goesOn},
	"amplop.system-email-change-notice": {resumed, goesOn},
	"amplop.restore-notice":             {resumed, cancelled},
	"amplop.cleanup":                    {compared, goesOn},
	"amplop.outgoing-message":           {resumed, goesOn},
	"amplop.account-removal":            {resumed, goesOn},
	"amplop.sync":                       {compared, savedAgain},
	"amplop.sync-schedule":              {compared, goesOn},
	"amplop.message-bodies":             {compared, savedAgain},
	"amplop.message-bodies-schedule":    {compared, goesOn},
	"amplop.content-deletion":           {compared, goesOn},
	"amplop.account-content-deletion":   {compared, goesOn},
	"amplop.search-indexing":            {compared, goesOn},
	"amplop.search-account-removal":     {compared, goesOn},
	"amplop.search-rebuild":             {compared, goesOn},
	"amplop.search-rebuild-schedule":    {compared, goesOn},
	"amplop.search-member-rebuild":      {compared, goesOn},
}

// A copy registers exactly the jobs in mountedJobs. A run outlives the build
// that saved it, so a new or renamed job gets its row here with the test
// that holds what it saves. Nothing here checks that the first mark is true;
// [TestRestoreSettlesJobs] checks the second.
func TestMountJobs(t *testing.T) {
	// Given a worker with both areas' jobs, as a copy mounts them, with
	// Gmail offered.
	logger := slog.New(slog.DiscardHandler)
	w, err := dbosutil.NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", dbosutil.DefaultSettings(), logger)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, w.Shutdown()) })
	index := meilisearch.New(meilisearch.Settings{URL: "http://localhost"})
	gmail := google.New(google.Settings{ClientID: "a-client-id", ClientSecret: sensitive.NewText("a-client-secret")}, microtime.Now)
	identityArea := identity.New(nil, nil, nil, 0, nil, sensitive.Text{}, systemEmailSender("", microtime.Now, logger), microtime.Now, logger)
	mailArea := mail.New(nil, nil, nil, gmail, nil, index, microtime.Now, logger)
	noAttempts := func(context.Context) (int, bool, error) { return 0, false, nil }
	require.NoError(t, mountJobs(w, identityArea, mailArea, noAttempts, DefaultJobs()))

	// When the worker lists its jobs.
	registered := dbos.ListRegisteredWorkflows(w.Context())

	// Then each is a row, and each row is registered.
	names := map[string]bool{}
	for _, job := range registered {
		names[job.Name] = true
		assert.Contains(t, mountedJobs, job.Name, "a job is new or renamed: add its row, with what a restore does to its runs, and the test that holds what it saves (a resumed older run, or its names and shapes against literal text)")
	}
	for name := range mountedJobs {
		assert.True(t, names[name], "%s is in the table and no longer registered: a run an older build saved under it would never be taken", name)
	}
	for name, job := range mountedJobs {
		assert.Contains(t, []held{resumed, compared}, job.held, "%s: say how its saved names and shapes are held", name)
		assert.Contains(t, []restored{goesOn, cancelled, savedAgain}, job.restored, "%s: say what a restore does to its runs", name)
	}
}

// A copy whose cleanup of attempts cannot be scheduled does not start: the
// rows would keep strangers' emails for good, and nothing would say so.
func TestMountJobsAttemptCleanupRefused(t *testing.T) {
	// Given a worker that already has a cleanup of that name, which the job
	// kit refuses to add twice.
	w, err := dbosutil.NewWorker(t.Context(), databaseSettings(postgrestest.Migrated(t)), "amplop test", "worker", dbosutil.DefaultSettings(), slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, w.Shutdown()) })
	noAttempts := func(context.Context) (int, bool, error) { return 0, false, nil }
	require.NoError(t, w.AddCleanup("attempts", noAttempts, dbosutil.Hourly))

	// When the jobs are mounted.
	err = mountJobs(w, nil, nil, noAttempts, DefaultJobs())

	// Then the first error comes back, before either area's jobs are added.
	assert.ErrorContains(t, err, "schedule attempts cleanup: ")
}

// searchStandIn returns the address of a Meilisearch stand-in holding one
// member's index, and the count of settings updates it received. It
// answers 500 to the first list of indexes when failFirst is set, and
// reports the settings task as taskStatus.
func searchStandIn(t *testing.T, failFirst bool, taskStatus string) (string, *atomic.Int64) {
	t.Helper()
	var lists, updates atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/indexes":
			if lists.Add(1) == 1 && failFirst {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"down","code":"internal","type":"internal","link":""}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[{"uid":"messages_1"}],"offset":0,"limit":20,"total":1}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/indexes/messages_1/settings":
			updates.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":7,"indexUid":"messages_1","status":"enqueued","type":"settingsUpdate","enqueuedAt":"2026-01-01T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/7":
			_, _ = w.Write([]byte(`{"uid":7,"indexUid":"messages_1","status":"` + taskStatus + `","type":"settingsUpdate"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, &updates
}

// inOrder reports whether got holds each of lines, in their order.
func inOrder(got string, lines []string) bool {
	for _, line := range lines {
		at := strings.Index(got, line)
		if at < 0 {
			return false
		}
		got = got[at+len(line):]
	}
	return true
}

// A failed attempt to apply the search index's settings is logged as an
// error and tried again after jobs.SearchRetry, until one succeeds, and
// none after it. An attempt a failing Meilisearch ended, or whose task
// outlasts jobs.SearchAttempt, is logged as a warning.
func TestApplySearchSettings(t *testing.T) {
	const notApplied = `msg="search settings not applied; trying again later"`
	cases := map[string]struct {
		failFirst   bool
		taskStatus  string
		want        []string
		wantUpdates int64 // 0: not counted, as a task that does not succeed is sent again on every attempt
	}{
		"unavailable, then succeeds": {true, "succeeded", []string{"level=WARN " + notApplied, `level=INFO msg="search settings applied"`}, 1},
		"task fails":                 {false, "failed", []string{"level=ERROR " + notApplied, "level=ERROR " + notApplied}, 0},
		"task outlasts":              {false, "processing", []string{"level=WARN " + notApplied, "level=WARN " + notApplied}, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given a stand-in for Meilisearch and short waits.
			address, updates := searchStandIn(t, c.failFirst, c.taskStatus)
			index := meilisearch.New(meilisearch.Settings{URL: address, Key: sensitive.NewText("a-test-master-key"), IndexPrefix: "messages_"})
			jobs := DefaultJobs()
			jobs.SearchAttempt = 200 * time.Millisecond
			jobs.SearchRetry = 10 * time.Millisecond
			logs := gatedio.NewByteBuffer()
			logger := slog.New(slog.NewTextHandler(logs, nil))

			// When the copy applies the settings.
			stop := applySearchSettings(context.Background(), index, jobs, logger)
			t.Cleanup(stop)

			// Then its log holds each line, in order. The limit only
			// reports a loop that stopped trying.
			require.Eventually(t, func() bool { return inOrder(logs.String(), c.want) }, 10*time.Second, 10*time.Millisecond)
			if c.wantUpdates == 0 {
				return
			}

			// And once the loop has ended, it sent the settings only for
			// the attempt that succeeded.
			stop()
			assert.Equal(t, c.wantUpdates, updates.Load(), "settings updates sent; log:\n%s", logs.String())
		})
	}
}

// A start of the background work that ends soon after a stop was asked for is
// not cut short: it counts as it ended.
func TestLaunchEndsAfterStop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a stop, and a launch that needs a part of the wait more.
		wait := DefaultJobs().LaunchWait
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		errLaunch := errors.New("the launch's own end")
		launch := func() error {
			time.Sleep(wait / 2)
			return errLaunch
		}
		shutdowns := 0
		shutdown := func() error {
			shutdowns++
			return nil
		}

		// When
		err := launchUntil(ctx, wait, launch, shutdown)
		// A launch must not outlive the test, or synctest ends every test.
		time.Sleep(wait)

		// Then
		require.ErrorIs(t, err, errLaunch)
		assert.Zero(t, shutdowns)
	})
}

// A start of the background work that goes on after a stop is shut down after
// launchWait, amplop's own, and what the shutdown says decides whether work was
// left running, not the launch it cut short.
func TestLaunchCutShort(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a stop, and a launch that goes on until it is shut down, or for
		// long after launchWait, so that it ends also when nothing cuts it.
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		down := make(chan struct{})
		errLaunch, errShutdown := errors.New("the launch was cut"), errors.New("work left running")
		launch := func() error {
			select {
			case <-down:
			case <-time.After(2 * launchWait):
			}
			return errLaunch
		}
		shutdown := func() error {
			close(down)
			return errShutdown
		}
		began := microtime.Now()

		// When
		err := launchUntil(ctx, DefaultJobs().LaunchWait, launch, shutdown)

		// Then
		assert.Equal(t, launchWait, time.Since(began))
		require.ErrorIs(t, err, context.Canceled)
		require.ErrorIs(t, err, errShutdown)
		assert.NotErrorIs(t, err, errLaunch)
	})
}
