package mailjobs

import (
	"context"
	"errors"
	neturl "net/url"
	"testing"
	"testing/synctest"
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

// A sync's step that keeps failing waits between its tries as its policy
// says, the first wait and then twice as long each time, at most the
// longest, and fails once its retries are spent. Time in a synctest bubble
// moves only when every goroutine waits
// (https://pkg.go.dev/testing/synctest), so the waits read are exact and no
// real time passes.
func TestSyncRetryWaits(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a policy whose waits reach its longest before its last retry,
		// and a step that keeps failing.
		policy := dbosutil.Retries{Attempts: 4, Base: time.Second, Ceiling: 5 * time.Second}
		var tries []time.Time
		step := func(context.Context) (string, error) {
			tries = append(tries, microtime.Now())
			return "", provider.ErrBusy
		}

		// When a sync runs it.
		result, err := retrySync(t.Context(), policy, discard, "copy page", step)

		// Then the waits doubled up to the longest, and the step failed.
		require.NoError(t, err)
		assert.Equal(t, mailsync.EndingFail, result.Ending)
		var waits []time.Duration
		for n := range len(tries) - 1 {
			waits = append(waits, tries[n+1].Sub(tries[n]))
		}
		assert.Equal(t, []time.Duration{time.Second, 2 * time.Second, 4 * time.Second, 5 * time.Second}, waits)
	})
}

// scriptedMail stands in for Gmail, at the edge a sync reads an account's
// mail by, [mailsync.Connector], whose reads answer as the test sets before
// the worker starts.
type scriptedMail struct {
	// pages are the listing's pages, by the token that asks for each: empty
	// for the first.
	pages map[string]mailsync.MessagePage
	// listErr is what listing the page a token asks for returns instead.
	listErr map[string]error
	// has are the messages Gmail still has, by ProviderID: one fetched that
	// is not here is gone, as [mailsync.Fetched] says.
	has map[string]mailsync.Message
	// changes is the one page of changes.
	changes mailsync.ChangePage
}

func (*scriptedMail) Mailboxes(context.Context, connectedaccount.AccessToken) ([]mailsync.Mailbox, error) {
	return nil, nil
}

func (*scriptedMail) Position(context.Context, connectedaccount.AccessToken) (string, error) {
	return "2", nil
}

func (m *scriptedMail) ListMessages(_ context.Context, _ connectedaccount.AccessToken, query mailsync.ListQuery) (mailsync.MessagePage, error) {
	if err := m.listErr[query.PageToken]; err != nil {
		return mailsync.MessagePage{}, err
	}
	return m.pages[query.PageToken], nil
}

func (m *scriptedMail) Messages(_ context.Context, _ connectedaccount.AccessToken, _ int64, providerIDs []string) (mailsync.Fetched, error) {
	var fetched mailsync.Fetched
	for _, id := range providerIDs {
		message, ok := m.has[id]
		if !ok {
			fetched.Gone = append(fetched.Gone, id)
			continue
		}
		fetched.Messages = append(fetched.Messages, message)
	}
	return fetched, nil
}

func (m *scriptedMail) Changes(context.Context, connectedaccount.AccessToken, string, string) (mailsync.ChangePage, error) {
	return m.changes, nil
}

// syncStack is an [accountStack] whose syncs read the account's mail from
// mail.
type syncStack struct {
	*accountStack
	mail *scriptedMail
}

func newSyncStack(t *testing.T) *syncStack {
	t.Helper()
	mail := &scriptedMail{pages: map[string]mailsync.MessagePage{}, listErr: map[string]error{}, has: map[string]mailsync.Message{}}
	return &syncStack{accountStack: newAccountStack(t, mail), mail: mail}
}

// saveCopy saves a message for each of providerIDs in the copy, as an
// earlier sync left them, which Gmail still has, and leaves the account's
// sync state as change makes the one its connect saved.
func (s *syncStack) saveCopy(t *testing.T, change func(*mailsync.SyncState), providerIDs ...string) {
	t.Helper()
	var saved []mailsync.Message
	for _, id := range providerIDs {
		message := mailsync.Message{ProviderID: id, ThreadID: "t-" + id, InternalDate: s.now.Add(-time.Hour), Version: 1}
		s.mail.has[id] = message
		saved = append(saved, message)
	}
	_, err := s.db.UpdateSyncedMail(t.Context(), s.account, func(current mailsync.SyncState) (mailsync.Change, error) {
		change(&current)
		return mailsync.Change{State: current, Saved: saved}, nil
	})
	require.NoError(t, err)
}

// copied returns the ProviderIDs of the messages the copy holds, in order.
func (s *syncStack) copied(t *testing.T) []string {
	t.Helper()
	rows, err := s.conn.Query(t.Context(),
		"SELECT provider_message_id FROM messages WHERE connected_account_id = $1 ORDER BY provider_message_id", s.account)
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return ids
}

// sync launches a worker, retrying as waits says, which runs the sync the
// connect saved, and returns what that run ended with.
func (s *syncStack) sync(t *testing.T, waits Waits) (SyncOutput, error) {
	t.Helper()
	worker := s.worker(t, waits)
	var id string
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT workflow_uuid FROM dbos.workflow_status WHERE name = $1", syncWorkflow).Scan(&id))
	handle, err := dbos.RetrieveWorkflow[SyncOutput](worker.Context(), id)
	require.NoError(t, err)
	return handle.GetResult(dbos.WithHandleTimeout(wait))
}

// A full sync deletes a message gone before its fetch with the page that
// listed it, not with the sweep after the last page: a full sync that
// fails on a later page, and so never sweeps, has already deleted it.
func TestSyncFullGoneBeforeFetch(t *testing.T) {
	// Given a copy that holds two messages from a full sync that ended
	// waiting, and a Gmail that lists both on the first page, no longer has
	// the second when it is fetched, and keeps failing the second page's
	// listing.
	s := newSyncStack(t)
	s.saveCopy(t, func(state *mailsync.SyncState) { state.Generation = 1 }, "m1", "m2")
	s.mail.pages[""] = mailsync.MessagePage{ProviderIDs: []string{"m1", "m2"}, NextPageToken: "page-2"}
	delete(s.mail.has, "m2")
	s.mail.listErr["page-2"] = errors.New("gmail unavailable")
	waits := DefaultWaits()
	waits.SyncRetries = quick(waits.SyncRetries)

	// When the account's full sync runs.
	output, err := s.sync(t, waits)

	// Then it failed on the second page, before any sweep, and the copy
	// holds the first message alone.
	require.ErrorContains(t, err, errSyncFailed.Error())
	assert.Equal(t, SyncOutput{Kind: mailsync.KindFull, Status: mailsync.StatusFailed}, output)
	assert.Equal(t, []string{"m1"}, s.copied(t))
}

// A poll deletes a message gone before its fetch: one the changes say to
// read again, which Gmail no longer has when the poll fetches it, leaves
// the copy with that poll, not with the next one.
func TestSyncPollGoneBeforeFetch(t *testing.T) {
	// Given a complete copy that holds two messages, and a Gmail whose
	// changes say to read the second again, and which no longer has it
	// when it is fetched.
	s := newSyncStack(t)
	s.saveCopy(t, func(state *mailsync.SyncState) {
		state.Status, state.Position, state.Generation = mailsync.StatusComplete, "1", 1
	}, "m1", "m2")
	s.mail.changes = mailsync.ChangePage{Reread: []string{"m2"}, Position: "2"}
	delete(s.mail.has, "m2")

	// When the account's poll runs.
	output, err := s.sync(t, DefaultWaits())

	// Then the copy holds the first message alone.
	require.NoError(t, err)
	assert.Equal(t, SyncOutput{Kind: mailsync.KindPoll, Status: mailsync.StatusComplete}, output)
	assert.Equal(t, []string{"m1"}, s.copied(t))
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
