package mailjobs

import (
	"context"
	"errors"
	neturl "net/url"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/s3"
	"amplop/internal/mail/provider"
	"amplop/internal/mail/provider/google"
	"amplop/internal/util/microtime"
)

// syncServices returns the jobs' services with sync's and message
// content's built on the database at url, as package mail builds them with
// a Google client, and the kit's client on it. Both close when the test
// ends.
func syncServices(t *testing.T, url string) (Services, *dbosutil.Client) {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	pool, err := postgres.Open(t.Context(), databaseSettings(url), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	client := NewClient(kit)
	db := mailstore.New(pool, client)
	accounts, gmail := gmailAccounts(), gmailClient()
	syncs := mailsync.New(db, accounts, client, gmail, microtime.Now, discard)
	// Built only: these tests store no content, so nothing calls it.
	content := s3.New(s3.Settings{Endpoint: &neturl.URL{Scheme: "http", Host: "localhost"}})
	messageContent := messagecontent.New(db, accounts, syncs, content, gmail, microtime.Now, discard)
	return Services{Accounts: accounts, Syncs: syncs, MessageContent: messageContent}, kit
}

// syncScheduleWorker launches a worker on url with services, with its
// schedules paused so only the test fires one, and shuts it down when the
// test ends.
func syncScheduleWorker(t *testing.T, url string, services Services) *dbosutil.Worker {
	t.Helper()
	settings := dbosutil.DefaultSettings()
	// A run firing on the minute during a test would race with the trigger.
	settings.PauseSchedules = true
	worker, err := dbosutil.NewWorker(databaseSettings(url), "amplop test", "worker", settings, discard)
	require.NoError(t, err)
	require.NoError(t, Register(worker, services, DefaultWaits(), discard))
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// The worker schedules syncs every minute, in UTC.
func TestSyncSchedule(t *testing.T) {
	url := postgrestest.Migrated(t)
	services, _ := syncServices(t, url)
	worker := syncScheduleWorker(t, url, services)

	schedule, err := dbos.GetSchedule(worker.Context(), syncSchedule)
	require.NoError(t, err)

	assert.Equal(t, "0 * * * * *", schedule.Schedule)
	assert.Equal(t, "UTC", schedule.CronTimezone)
	assert.Equal(t, syncScheduleWorkflow, schedule.WorkflowName)
}

// The client counts a run of the schedule only inside the window it is
// given, counted back from now: one that ends now holds no run made
// before.
func TestScheduleSucceeded(t *testing.T) {
	url := postgrestest.Migrated(t)
	services, kit := syncServices(t, url)
	worker := syncScheduleWorker(t, url, services)
	client := NewClient(kit)
	handle, err := dbos.TriggerSchedule[int](worker.Context(), syncSchedule)
	require.NoError(t, err)
	_, err = handle.GetResult(dbos.WithHandleTimeout(wait))
	require.NoError(t, err)

	succeeded, err := client.SyncScheduleSucceeded(t.Context(), 0)
	require.NoError(t, err)

	assert.False(t, succeeded)
}

// A worker without Google deletes Gmail's schedules an earlier start
// saved, so no run fires for a workflow it lacks.
func TestGmailSchedulesDeleted(t *testing.T) {
	url := postgrestest.Migrated(t)
	services, _ := syncServices(t, url)
	first, err := newWorker(url, "worker", services, DefaultWaits(), discard)
	require.NoError(t, err)
	_, syncErr := dbos.GetSchedule(first.Context(), syncSchedule)
	_, bodiesErr := dbos.GetSchedule(first.Context(), messageBodiesSchedule)
	require.NoError(t, first.Shutdown())
	require.NoError(t, errors.Join(syncErr, bodiesErr), "the first worker saved both")

	noGmail := connectedaccount.New(nil, nil, google.New(google.Settings{}, microtime.Now), microtime.Now)
	services.Accounts = noGmail
	second, err := newWorker(url, "worker", services, DefaultWaits(), discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, second.Shutdown()) })

	for _, schedule := range []string{syncSchedule, messageBodiesSchedule} {
		_, err = dbos.GetSchedule(second.Context(), schedule)
		assert.ErrorIs(t, err, dbos.ErrScheduleNotFound, schedule)
	}
}

// A full sync polls after every pollEveryPages pages of its copy, counted
// in pages so a resumed run polls where the first did.
func TestSyncPollAfterPage(t *testing.T) {
	var polled []int
	for page := range 3 * pollEveryPages {
		if pollAfterPage(page) {
			polled = append(polled, page)
		}
	}

	assert.Equal(t, []int{pollEveryPages - 1, 2*pollEveryPages - 1, 3*pollEveryPages - 1}, polled)
}

// Full sync steps are retried 4 more times, waiting 30 seconds, then 1, 2,
// and 2 minutes, as the backend README says.
func TestSyncRetryPolicy(t *testing.T) {
	policy := DefaultWaits().SyncRetries
	assert.Equal(t, dbosutil.Retries{Attempts: 4, Base: 30 * time.Second, Ceiling: 2 * time.Minute}, policy)
	waits := make([]time.Duration, policy.Attempts)
	for i := range waits {
		waits[i] = policy.Wait(i)
	}
	assert.Equal(t, []time.Duration{30 * time.Second, time.Minute, 2 * time.Minute, 2 * time.Minute}, waits)
}

// A worker stopping while a step waits to retry stops the step at once,
// after one try: the run resumes at the step rather than failing.
func TestSyncRetryStopped(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	tries := 0
	fn := func(context.Context) (string, error) {
		tries++
		if tries == 1 {
			// The worker stops while the step waits its first 30 seconds.
			time.AfterFunc(50*time.Millisecond, cancel)
		}
		return "", provider.ErrBusy
	}

	started := microtime.Now()
	result, err := retrySync(ctx, DefaultWaits().SyncRetries, discard, "copy page", fn)

	require.ErrorIs(t, err, context.Canceled)
	assert.Equal(t, stepResult[string]{}, result)
	assert.Equal(t, 1, tries)
	assert.Less(t, time.Since(started), 5*time.Second)
}

// A schedule read whose caller gives up stops, even while DBOS's table is
// locked, so a request never holds a connection past its end, and reports
// the caller's deadline, which the API answers with 503.
func TestClientScoped(t *testing.T) {
	url := postgrestest.Migrated(t)
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	client := NewClient(kit)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close(context.Background())) })
	tx, err := conn.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, tx.Rollback(context.Background())) })
	_, err = tx.Exec(t.Context(), "LOCK TABLE dbos.workflow_status IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)

	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	started := microtime.Now()
	_, err = client.SyncScheduleSucceeded(ctx, time.Minute)

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Less(t, time.Since(started), 2*time.Second)
}
