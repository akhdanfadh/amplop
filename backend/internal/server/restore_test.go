package server

import (
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail"
	"amplop/internal/mail/mailjobs"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// The schedules this file's test fires, by the names DBOS saves them under.
const (
	syncSchedule    = "amplop.sync.minutely"
	bodiesSchedule  = "amplop.message-bodies.minutely"
	rebuildSchedule = "amplop.search-rebuild.nightly"
	cleanupSchedule = "amplop.cleanup.attempts"
)

// onlyRebuilds is a queue that holds no run while a worker of this file's test
// listens to it alone, so the worker takes only its schedules' runs.
const onlyRebuilds = "amplop.search-rebuild"

// An operator whose record-restore could not print its answer reads why. The
// restore is recorded all the same.
func TestRecordRestoreOutputFails(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)

	// When
	err := RecordRestore(t.Context(), databaseSettings(url), failingWriter{}, microtime.Now)

	// Then
	require.ErrorIs(t, err, errOutput)
	db, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	defer db.Close()
	var recorded int
	require.NoError(t, db.QueryRow(t.Context(), "SELECT count(*) FROM recorded_restore").Scan(&recorded))
	assert.Equal(t, 1, recorded)
}

// jobRun is what the test reads of a job run.
type jobRun struct {
	Name, Deduplication string
	Status              dbos.WorkflowStatusType
}

// readJobRuns returns every job run client sees, by ID.
func readJobRuns(t require.TestingT, client dbos.Client) map[string]jobRun {
	runs, err := dbos.ListWorkflows(client, dbos.WithFilterLoadInput(false), dbos.WithFilterLoadOutput(false))
	require.NoError(t, err)
	read := map[string]jobRun{}
	for _, run := range runs {
		read[run.ID] = jobRun{Name: run.Name, Deduplication: run.DeduplicationID, Status: run.Status}
	}
	return read
}

// waitForRuns waits until each of jobs has a run with status.
func waitForRuns(t *testing.T, client dbos.Client, status dbos.WorkflowStatusType, jobs ...string) {
	t.Helper()
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		found := map[string]bool{}
		for _, run := range readJobRuns(collect, client) {
			found[run.Name] = found[run.Name] || run.Status == status
		}
		for _, job := range jobs {
			assert.True(collect, found[job], "%s has no run that is %s", job, status)
		}
	}, time.Minute, 10*time.Millisecond)
}

// A restore does to the runs of every job, left pending by a worker that
// stopped, what the job's row in [mountedJobs] says. A job whose run is saved
// again gets a new run with the same deduplication ID from its schedule, and
// never two.
func TestRestoreSettlesJobs(t *testing.T) {
	// Given a member whose first account is being copied, and whose second is
	// complete with a message that lacks its text, and Meilisearch with an index
	// to rebuild. No key opens the accounts' tokens, so nothing asks Gmail.
	url := postgrestest.Migrated(t)
	pool, err := pgxpool.New(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	const copied, complete = 1, 2
	for _, statement := range []string{
		`INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now())`,
		`INSERT INTO connected_accounts (user_id, provider, email, oauth_subject, refresh_token_key_id, refresh_token_ciphertext, color, created_at)
			SELECT users.id, 'gmail', name || '@example.com', name, 'lost', '\x01', color, now() FROM users, (VALUES ('alex', 1), ('blair', 2)) account (name, color) ORDER BY color`,
		`INSERT INTO sync_states (connected_account_id, status) VALUES (1, 'running')`,
		`INSERT INTO sync_states (connected_account_id, status, position, last_synced_at) VALUES (2, 'complete', '1', now())`,
		`INSERT INTO messages (connected_account_id, provider_message_id, provider_thread_id, internal_date, subject,
			from_addresses, reply_to_addresses, to_addresses, cc_addresses, preview, seen, flagged,
			provider_version, internet_message_id, in_reply_to, internet_references, sync_generation)
			VALUES (2, 'm1', 't1', now(), '', '[]', '[]', '[]', '[]', '', false, false, 1, '', '{}', '{}', 1)`,
	} {
		_, err := pool.Exec(t.Context(), statement)
		require.NoError(t, err, statement)
	}
	keys, err := encryption.New(base64.StdEncoding.EncodeToString(make([]byte, 32)))
	require.NoError(t, err)
	meilisearchURL, _ := searchStandIn(t, false, "succeeded")

	// Workers named gone, with both areas' jobs as a copy mounts them.
	logger := slog.New(slog.DiscardHandler)
	client, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test client", logger)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, client.Close()) })
	launch := func(queues ...string) *dbosutil.Worker {
		jobs := DefaultJobs()
		jobs.Kit = dbosutil.Settings{QueuePoll: 10 * time.Millisecond, PauseSchedules: true}
		w, err := dbosutil.NewWorker(t.Context(), databaseSettings(url), "amplop test worker", "gone", jobs.Kit, logger)
		require.NoError(t, err)
		t.Cleanup(func() { assert.NoError(t, w.Shutdown()) })
		index := meilisearch.New(meilisearch.Settings{URL: meilisearchURL, IndexPrefix: "messages_"})
		gmail := google.New(google.Settings{ClientID: "a-client-id", ClientSecret: sensitive.NewText("a-client-secret")}, microtime.Now)
		identityArea := identity.New(pool, client, keys, 0, nil, sensitive.Text{}, systemEmailSender("", microtime.Now, logger), microtime.Now, logger)
		mailArea := mail.New(pool, client, keys, gmail, nil, index, microtime.Now, logger)
		noAttempts := func(context.Context) (int, bool, error) { return 0, false, nil }
		require.NoError(t, mountJobs(w, identityArea, mailArea, noAttempts, jobs))
		if len(queues) > 0 {
			dbos.ListenQueues(w.Context(), queues...)
		}
		require.NoError(t, w.Launch())
		return w
	}
	fire := func(schedules ...string) {
		for _, schedule := range schedules {
			_, err := dbos.TriggerSchedule[any](client.DBOS(), schedule)
			require.NoError(t, err)
		}
	}

	// 1. Let a worker save the runs that only a schedule's run saves.
	worker := launch(onlyRebuilds)
	fire(bodiesSchedule, rebuildSchedule)
	waitForRuns(t, client.DBOS(), dbos.WorkflowStatusEnqueued, "amplop.message-bodies", "amplop.search-member-rebuild")
	waitForRuns(t, client.DBOS(), dbos.WorkflowStatusSuccess, "amplop.message-bodies-schedule")
	require.NoError(t, worker.Shutdown())

	// 2. Save the others as amplop does.
	fire(syncSchedule, bodiesSchedule, cleanupSchedule)
	require.NoError(t, pgx.BeginFunc(t.Context(), pool, func(tx pgx.Tx) error {
		ctx, member := t.Context(), memberid.From(1)
		emails, mails := identityjobs.NewClient(client), mailjobs.NewClient(client)
		require.NoError(t, emails.EnqueuePasswordResetLink(ctx, tx, member))
		require.NoError(t, emails.EnqueuePasswordChangedNotice(ctx, tx, member, microtime.Now()))
		require.NoError(t, emails.EnqueueRecoveryNotice(ctx, tx, member, microtime.Now()))
		require.NoError(t, emails.EnqueueSystemEmailChangeNotice(ctx, tx, 1, member, microtime.Now()))
		require.NoError(t, emails.EnqueueRestoreNotice(ctx, tx, member))
		saved, err := mails.EnqueueSync(ctx, tx, copied)
		require.NoError(t, err)
		require.True(t, saved)
		require.NoError(t, mails.EnqueueOutgoingMessage(ctx, tx, uuid.New()))
		require.NoError(t, mails.EnqueueAccountRemoval(ctx, tx, 1))
		require.NoError(t, mails.EnqueueContentDeletion(ctx, tx, complete, []uuid.UUID{uuid.New()}))
		require.NoError(t, mails.EnqueueAccountContentDeletion(ctx, tx, copied))
		// A member's search runs go one at a time, so each is another's.
		require.NoError(t, mails.EnqueueSearchIndexing(ctx, tx, memberid.From(2), []uuid.UUID{uuid.New()}))
		return mails.EnqueueSearchAccountRemoval(ctx, tx, memberid.From(3), copied)
	}))
	rebuild, stopWaiting := context.WithCancel(t.Context())
	rebuilt := make(chan error, 1)
	go func() {
		_, err := mailjobs.NewClient(client).RebuildSearch(rebuild, time.Minute)
		rebuilt <- err
	}()
	waitForRuns(t, client.DBOS(), dbos.WorkflowStatusEnqueued, "amplop.search-rebuild")
	stopWaiting()
	require.ErrorContains(t, postgrestest.Receive(t, rebuilt, "the rebuild's wait did not end"), "goes on in the worker")

	// 3. Let a worker take every run, and stop it before any run's first step:
	// DBOS looks that step up in the table this holds.
	holder, err := pool.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(context.Background()) //nolint:errcheck // Its error only says the transaction already ended.
	_, err = holder.Exec(t.Context(), "LOCK TABLE dbos.operation_outputs IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	worker = launch()
	var jobs []string
	for job := range mountedJobs {
		jobs = append(jobs, job)
	}
	waitForRuns(t, client.DBOS(), dbos.WorkflowStatusPending, jobs...)
	// The lookup goes on after the stop, so let it end once the stop has begun.
	stopped := make(chan error, 1)
	go func() { stopped <- worker.Shutdown() }()
	postgrestest.Receive(t, worker.Context().Done(), "the worker did not begin to stop")
	require.NoError(t, holder.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, stopped, "the worker did not stop"))

	// 4. Back the database up, lose every run, and restore it.
	before := readJobRuns(t, client.DBOS())
	restore := postgrestest.Backup(t, url)
	_, err = pool.Exec(t.Context(), "DELETE FROM dbos.workflow_status")
	require.NoError(t, err)
	restore(t)
	require.NoError(t, RecordRestore(t.Context(), databaseSettings(url), io.Discard, microtime.Now))

	// When
	require.NoError(t, Migrate(t.Context(), databaseSettings(url), logger))

	// Then
	after := readJobRuns(t, client.DBOS())
	// The second account's sync is new: the schedule starts one for a complete
	// account whose position it cannot read (mailsync.Service.Due).
	again := map[string]int{"sync-2": 1}
	for id, run := range before {
		if run.Status != dbos.WorkflowStatusPending {
			continue
		}
		job := mountedJobs[run.Name]
		assert.Equal(t, job.restored == savedAgain, run.Deduplication != "", "%s: whether its run has a deduplication ID", run.Name)
		want := dbos.WorkflowStatusCancelled
		if job.restored == goesOn {
			want = dbos.WorkflowStatusEnqueued
		}
		assert.Equal(t, want, after[id].Status, "%s: its run after the restore", run.Name)
		if job.restored == savedAgain {
			again[run.Deduplication] = 1
		}
	}

	// And the schedules save the runs that are to be saved again, once each. A
	// schedule's runs that went on do so too, so all of them end first.
	launch(onlyRebuilds)
	fire(bodiesSchedule, syncSchedule)
	require.EventuallyWithT(t, func(collect *assert.CollectT) {
		for _, run := range readJobRuns(collect, client.DBOS()) {
			if run.Name == "amplop.message-bodies-schedule" || run.Name == "amplop.sync-schedule" {
				assert.Equal(collect, dbos.WorkflowStatusSuccess, run.Status, run.Name)
			}
		}
	}, time.Minute, 10*time.Millisecond)
	saved := map[string]int{}
	for id, run := range readJobRuns(t, client.DBOS()) {
		if _, old := before[id]; !old && run.Deduplication != "" {
			saved[run.Deduplication]++
		}
	}
	assert.Equal(t, again, saved)
}
