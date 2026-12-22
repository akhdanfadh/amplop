package mailjobs

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/search"
)

// searchCall is one call a [fakeSearch] took.
type searchCall struct {
	Owner     int64
	IDs       []uuid.UUID
	AccountID int64 // set for a removal
}

// fakeSearch records each call and answers err.
type fakeSearch struct {
	err error

	mu    sync.Mutex
	calls []searchCall
}

func (f *fakeSearch) Index(_ context.Context, owner int64, ids []uuid.UUID) error {
	f.record(searchCall{Owner: owner, IDs: slices.Clone(ids)})
	return f.err
}

func (f *fakeSearch) RemoveAccount(_ context.Context, owner, accountID int64) error {
	f.record(searchCall{Owner: owner, AccountID: accountID})
	return f.err
}

func (f *fakeSearch) record(call searchCall) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, call)
}

// state returns the calls so far.
func (f *fakeSearch) state() []searchCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// searchWorker launches a worker on url writing to index, retrying as jobs
// says.
func searchWorker(t *testing.T, url string, index searchIndex, jobs Waits) *dbosutil.Worker {
	t.Helper()
	worker, err := newWorker(url, "worker", Services{SearchIndex: index}, jobs, discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// enqueueIndexing queues owner's indexing of ids in owner's partition, as
// the client does.
func enqueueIndexing(t *testing.T, worker *dbosutil.Worker, owner int64, ids []uuid.UUID) dbos.WorkflowHandle[int] {
	t.Helper()
	handle, err := dbos.Enqueue[int](worker.Context(), searchQueue, searchIndexingWorkflow,
		SearchIndexingInput{OwnerUserID: owner, MessageIDs: ids},
		dbos.WithEnqueueQueuePartitionKey(searchPartition(owner)))
	require.NoError(t, err)
	return handle
}

// newIDs returns n new message IDs.
func newIDs(n int) []uuid.UUID {
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = uuid.New()
	}
	return ids
}

// A run indexes its messages in batches of at most 100, in order, and
// returns how many it took.
func TestSearchIndexing(t *testing.T) {
	index := &fakeSearch{}
	worker := searchWorker(t, postgrestest.Migrated(t), index, DefaultWaits())
	ids := newIDs(250)

	indexed, err := enqueueIndexing(t, worker, 7, ids).GetResult(dbos.WithHandleTimeout(wait))

	require.NoError(t, err)
	assert.Equal(t, 250, indexed)
	assert.Equal(t, []searchCall{
		{Owner: 7, IDs: ids[:100]},
		{Owner: 7, IDs: ids[100:200]},
		{Owner: 7, IDs: ids[200:]},
	}, index.state())
}

// An index that keeps failing is retried with its policy, and the run
// fails.
func TestSearchIndexingGivesUp(t *testing.T) {
	jobs := DefaultWaits()
	jobs.SearchRetries = quick(jobs.SearchRetries)
	index := &fakeSearch{err: errors.New("index down")}
	worker := searchWorker(t, postgrestest.Migrated(t), index, jobs)

	_, err := enqueueIndexing(t, worker, 7, newIDs(1)).GetResult(dbos.WithHandleTimeout(wait))

	require.ErrorContains(t, err, "index down")
	assert.Len(t, index.state(), 8, "the first attempt and 7 retries")
}

// Search writes are retried 7 more times, waiting 1, 2, 4, 8, then 15
// minutes three times, about an hour, as the docs promise.
func TestSearchRetryPolicy(t *testing.T) {
	assert.Equal(t, dbosutil.Retries{Attempts: 7, Base: time.Minute, Ceiling: 15 * time.Minute}, DefaultWaits().SearchRetries)
}

// An account removal removes the account from its member's index.
func TestSearchAccountRemoval(t *testing.T) {
	index := &fakeSearch{}
	worker := searchWorker(t, postgrestest.Migrated(t), index, DefaultWaits())

	handle, err := dbos.Enqueue[struct{}](worker.Context(), searchQueue, searchAccountRemovalWorkflow,
		SearchAccountRemovalInput{OwnerUserID: 7, AccountID: 21},
		dbos.WithEnqueueQueuePartitionKey(searchPartition(7)))
	require.NoError(t, err)
	_, err = handle.GetResult(dbos.WithHandleTimeout(wait))

	require.NoError(t, err)
	assert.Equal(t, []searchCall{{Owner: 7, AccountID: 21}}, index.state())
}

// The search queue runs one of a member's runs at a time even after it was
// changed at runtime: every start restores it.
func TestSearchQueueRestored(t *testing.T) {
	url := postgrestest.Migrated(t)
	first := queueWorker(t, url)
	queue, err := dbos.RetrieveQueue(first.Context(), searchQueue)
	require.NoError(t, err)
	require.NoError(t, queue.SetPartitionConcurrency(first.Context(), new(5)))
	require.NoError(t, first.Shutdown())

	second := queueWorker(t, url)
	t.Cleanup(func() { assert.NoError(t, second.Shutdown()) })
	queue, err = dbos.RetrieveQueue(second.Context(), searchQueue)
	require.NoError(t, err)

	assert.Equal(t, new(1), queue.GetPartitionConcurrency())
}

// A sync write and a body save each save a search run in the member's
// partition, which a search worker runs.
func TestClientSearchIndexing(t *testing.T) {
	s := newContentStack(t)
	var member int64
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT user_id FROM connected_accounts WHERE id = $1", s.account).Scan(&member))
	require.NotEqual(t, member, s.account, "a run keyed by the account would pass")
	var message uuid.UUID
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT id FROM messages WHERE connected_account_id = $1", s.account).Scan(&message))

	queued := queuedRuns(t, s.url, searchIndexingWorkflow)

	index := &fakeSearch{}
	searchWorker(t, s.url, index, DefaultWaits())
	require.Eventually(t, func() bool { return len(index.state()) == 2 }, wait, 50*time.Millisecond)

	run := queuedRun{searchQueue, searchPartition(member)}
	assert.Equal(t, []queuedRun{run, run}, queued)
	assert.Equal(t, []searchCall{{Owner: member, IDs: []uuid.UUID{message}}, {Owner: member, IDs: []uuid.UUID{message}}}, index.state())
}

// A disconnect saves the removal of the account's messages from the
// search index on the search queue, in the member's partition, and a
// search worker removes the account's messages from the member's index.
func TestClientSearchAccountRemoval(t *testing.T) {
	// Given a member's connected account, through storage that saves
	// workflows with a Client.
	db, conn, url := clientStack(t)
	account, err := connectAdmin(t, db, conn)
	require.NoError(t, err)
	member := account.UserID.Int64()
	require.NotEqual(t, member, account.ID, "a run keyed by the account would pass")

	// When the member disconnects it.
	_, err = db.DeleteConnectedAccount(t.Context(), account.UserID, account.ID)
	require.NoError(t, err)

	// Then one removal is saved in the member's partition.
	assert.Equal(t, []queuedRun{{searchQueue, searchPartition(member)}}, queuedRuns(t, url, searchAccountRemovalWorkflow))

	// And a search worker removes the account from the member's index.
	index := &fakeSearch{}
	searchWorker(t, url, index, DefaultWaits())
	require.Eventually(t, func() bool { return len(index.state()) == 1 }, wait, 50*time.Millisecond)
	assert.Equal(t, []searchCall{{Owner: member, AccountID: account.ID}}, index.state())
}

// runs counts the saved runs of the workflow name.
func runs(t *testing.T, conn *pgx.Conn, name string) int {
	t.Helper()
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM dbos.workflow_status WHERE name = $1", name).Scan(&count))
	return count
}

// fakeRebuild lists owners and records each member's rebuild, answering
// rebuilt, or the owner's error in errs. A rebuild for an owner in hold
// waits until its channel closes.
type fakeRebuild struct {
	owners  []int64
	rebuilt map[int64]search.Rebuilt
	errs    map[int64]error
	hold    map[int64]chan struct{}

	mu     sync.Mutex
	calls  []int64
	listed int
}

func (f *fakeRebuild) Owners(context.Context) ([]int64, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed++
	return f.owners, nil
}

func (f *fakeRebuild) Owner(ctx context.Context, owner int64) (search.Rebuilt, error) {
	f.mu.Lock()
	f.calls = append(f.calls, owner)
	f.mu.Unlock()
	if gate, ok := f.hold[owner]; ok {
		select {
		case <-gate:
		case <-ctx.Done():
			return search.Rebuilt{}, ctx.Err()
		}
	}
	return f.rebuilt[owner], f.errs[owner]
}

// rebuilds returns the owners rebuilt so far, in order.
func (f *fakeRebuild) rebuilds() []int64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.calls)
}

// rebuildWorker launches a worker on url that indexes with index and
// rebuilds with rebuild, retrying as jobs says.
func rebuildWorker(t *testing.T, url string, index searchIndex, rebuild searchRebuild, jobs Waits) *dbosutil.Worker {
	t.Helper()
	worker, err := newWorker(url, "worker", Services{SearchIndex: index, SearchRebuild: rebuild}, jobs, discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

// newRebuildClient opens a client on url.
func newRebuildClient(t *testing.T, url string) *Client {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	client := NewClient(kit)
	return client
}

// queuedRun is the queue and partition a run was saved on.
type queuedRun struct {
	Queue, Partition string
}

// queuedRuns returns where each saved run of the workflow name was
// queued, sorted by partition.
func queuedRuns(t *testing.T, url, name string) []queuedRun {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	defer func() { assert.NoError(t, kit.Close()) }()
	saved, err := dbos.ListWorkflows(kit.DBOS(), dbos.WithFilterName(name))
	require.NoError(t, err)

	runs := make([]queuedRun, len(saved))
	for n, run := range saved {
		runs[n] = queuedRun{Queue: run.QueueName, Partition: run.QueuePartitionKey}
	}
	slices.SortFunc(runs, func(a, b queuedRun) int { return strings.Compare(a.Partition, b.Partition) })
	return runs
}

// A rebuild asked for through the client rebuilds each owner in their own
// partition, and returns what the members' rebuilds did, summed.
func TestSearchRebuild(t *testing.T) {
	url := postgrestest.Migrated(t)
	rebuild := &fakeRebuild{owners: []int64{7, 8, 9}, rebuilt: map[int64]search.Rebuilt{
		7: {Messages: 3, Leftovers: 1},
		8: {Messages: 2},
		9: {Removed: true},
	}}
	rebuildWorker(t, url, &fakeSearch{}, rebuild, DefaultWaits())

	output, err := newRebuildClient(t, url).RebuildSearch(t.Context(), wait)

	require.NoError(t, err)
	assert.Equal(t, SearchRebuildOutput{Members: 3, Messages: 5, Leftovers: 1, Removed: 1}, output)
	assert.ElementsMatch(t, []int64{7, 8, 9}, rebuild.rebuilds())
	// On the search queue, so a member's rebuild never runs beside their
	// indexing.
	assert.Equal(t, []queuedRun{{searchQueue, "7"}, {searchQueue, "8"}, {searchQueue, "9"}}, queuedRuns(t, url, searchMemberRebuildWorkflow))
}

// A member whose rebuild keeps failing fails the rebuild, naming them, but
// only once the other members' rebuilds have ended: 9 is held until 8 has
// failed, then fails too, so the error names both only if the rebuild
// waited for 9.
func TestSearchRebuildFails(t *testing.T) {
	jobs := DefaultWaits()
	jobs.SearchRetries = quick(jobs.SearchRetries)
	url := postgrestest.Migrated(t)
	release := make(chan struct{})
	down := errors.New("index down")
	rebuild := &fakeRebuild{
		owners: []int64{7, 8, 9},
		errs:   map[int64]error{8: down, 9: down},
		hold:   map[int64]chan struct{}{9: release},
	}
	worker := rebuildWorker(t, url, &fakeSearch{}, rebuild, jobs)
	client := newRebuildClient(t, url)

	count := func(owner int64) int {
		n := 0
		for _, o := range rebuild.rebuilds() {
			if o == owner {
				n++
			}
		}
		return n
	}

	done := make(chan error, 1)
	go func() {
		_, err := client.RebuildSearch(t.Context(), wait)
		done <- err
	}()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		failed, err := dbos.ListWorkflows(worker.Context(), dbos.WithFilterName(searchMemberRebuildWorkflow), dbos.WithFilterStatus(dbos.WorkflowStatusError))
		require.NoError(c, err)
		require.Len(c, failed, 1)
		assert.Equal(c, searchPartition(8), failed[0].QueuePartitionKey)
	}, wait, 20*time.Millisecond, "8's rebuild fails")
	close(release)
	err := postgrestest.Receive(t, done)

	require.ErrorContains(t, err, "search rebuild failed for 2 of 3 members, user IDs [8 9]")
	assert.Equal(t, 1, count(7))
	assert.Equal(t, 8, count(8), "the first attempt and 7 retries")
	assert.Equal(t, 8, count(9), "the first attempt and 7 retries")
}

// A client that stops waiting says so, and the rebuild goes on in the
// worker.
func TestSearchRebuildStopsWaiting(t *testing.T) {
	url := postgrestest.Migrated(t)
	release := make(chan struct{})
	rebuild := &fakeRebuild{owners: []int64{7}, hold: map[int64]chan struct{}{7: release}}
	worker := rebuildWorker(t, url, &fakeSearch{}, rebuild, DefaultWaits())

	_, err := newRebuildClient(t, url).RebuildSearch(t.Context(), time.Second)
	close(release)

	require.ErrorContains(t, err, "which goes on in the worker")
	require.Eventually(t, func() bool {
		runs, err := dbos.ListWorkflows(worker.Context(), dbos.WithFilterName(searchRebuildWorkflow), dbos.WithFilterStatus(dbos.WorkflowStatusSuccess))
		require.NoError(t, err)
		return len(runs) == 1
	}, wait, 50*time.Millisecond)
}

// The worker schedules the rebuild nightly at 03:00 UTC, and deletes the
// schedule when it does not rebuild.
func TestSearchRebuildSchedule(t *testing.T) {
	url := postgrestest.Migrated(t)
	first, err := newWorker(url, "worker", Services{SearchIndex: &fakeSearch{}, SearchRebuild: &fakeRebuild{}}, DefaultWaits(), discard)
	require.NoError(t, err)
	schedule, err := dbos.GetSchedule(first.Context(), searchRebuildSchedule)
	require.NoError(t, err)
	assert.Equal(t, "0 0 3 * * *", schedule.Schedule)
	assert.Equal(t, "UTC", schedule.CronTimezone)
	assert.Equal(t, searchRebuildScheduleWorkflow, schedule.WorkflowName)
	require.NoError(t, first.Shutdown())

	second, err := newWorker(url, "worker", Services{}, DefaultWaits(), discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, second.Shutdown()) })
	_, err = dbos.GetSchedule(second.Context(), searchRebuildSchedule)

	require.Error(t, err)
}

// The nightly run rebuilds every member as an asked-for one does.
func TestSearchRebuildNightly(t *testing.T) {
	rebuild := &fakeRebuild{owners: []int64{7, 8}, rebuilt: map[int64]search.Rebuilt{7: {Messages: 1}}}
	worker := rebuildWorker(t, postgrestest.Migrated(t), &fakeSearch{}, rebuild, DefaultWaits())

	handle, err := dbos.TriggerSchedule[SearchRebuildOutput](worker.Context(), searchRebuildSchedule)
	require.NoError(t, err)
	output, err := handle.GetResult(dbos.WithHandleTimeout(wait))

	require.NoError(t, err)
	assert.Equal(t, SearchRebuildOutput{Members: 2, Messages: 1}, output)
	assert.ElementsMatch(t, []int64{7, 8}, rebuild.rebuilds())
}

// A rebuild whose queueing waits for a lock held elsewhere stops at its
// limit, and saves nothing.
func TestClientRebuildCancelled(t *testing.T) {
	url := postgrestest.Migrated(t)
	client := newRebuildClient(t, url)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close(context.Background())) })
	lock, err := conn.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Rollback(context.Background()) })
	_, err = lock.Exec(t.Context(), "LOCK TABLE dbos.workflow_status IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)

	done := make(chan error, 1)
	go func() {
		_, err := client.RebuildSearch(t.Context(), time.Second)
		done <- err
	}()
	var rebuildErr error
	select {
	case rebuildErr = <-done:
	case <-time.After(wait):
		require.FailNow(t, "the rebuild still waits for the lock")
	}
	require.NoError(t, lock.Rollback(t.Context()))

	require.ErrorContains(t, rebuildErr, "stopped queueing the search rebuild")
	assert.Zero(t, runs(t, conn, searchRebuildWorkflow), "nothing was saved")
}

// A worker that stops during a member's rebuild repeats that member whole
// when it starts again, and the rebuild of every member keeps the owners
// it listed and the members' runs it queued.
func TestSearchRebuildResumes(t *testing.T) {
	url := postgrestest.Migrated(t)

	// Given a worker that stops while a member's rebuild runs.
	held := &fakeRebuild{owners: []int64{7}, hold: map[int64]chan struct{}{7: make(chan struct{})}}
	first, err := newWorker(url, "worker", Services{SearchIndex: &fakeSearch{}, SearchRebuild: held}, DefaultWaits(), discard)
	require.NoError(t, err)
	require.NoError(t, first.Launch())
	handle, err := dbos.Enqueue[SearchRebuildOutput](first.Context(), searchRebuildQueue, searchRebuildWorkflow, struct{}{})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return slices.Equal(held.rebuilds(), []int64{7}) }, wait, 20*time.Millisecond)
	require.NoError(t, first.Shutdown())

	// When it starts again with the same ID, with another owner since.
	rebuild := &fakeRebuild{owners: []int64{7, 8}, rebuilt: map[int64]search.Rebuilt{7: {Messages: 4}}}
	second := rebuildWorker(t, url, &fakeSearch{}, rebuild, DefaultWaits())
	resumed, err := dbos.RetrieveWorkflow[SearchRebuildOutput](second.Context(), handle.GetWorkflowID())
	require.NoError(t, err)
	output, err := resumed.GetResult(dbos.WithHandleTimeout(wait))

	// Then the member is rebuilt again, whole, and only that member.
	require.NoError(t, err)
	assert.Equal(t, SearchRebuildOutput{Members: 1, Messages: 4}, output)
	assert.Equal(t, []int64{7}, rebuild.rebuilds())
	assert.Zero(t, rebuild.listed, "the owners listed before the stop are kept")
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close(context.Background())) })
	assert.Equal(t, 1, runs(t, conn, searchMemberRebuildWorkflow))
}

// The names and shapes DBOS saves for the search index's jobs outlive the
// code: a run an older release saved resumes on this one, which reads them
// back (https://docs.dbos.dev/golang/tutorials/upgrading-workflows). DBOS
// saves inputs and outputs as JSON unless given another serializer, which
// amplop is not
// (https://docs.dbos.dev/golang/reference/workflows-steps#serialization).
func TestSearchSavedShapes(t *testing.T) {
	// Given a member's messages and account.
	message := uuid.MustParse("bfd62c98-8013-4f82-b058-bb9a15f96d6d")
	encoded := func(value any) string {
		t.Helper()
		raw, err := json.Marshal(value)
		require.NoError(t, err)
		return string(raw)
	}

	// When each name and shape is written as DBOS saves it, then it is what
	// earlier releases saved.
	assert.Equal(t, "amplop.search-indexing", searchIndexingWorkflow)
	assert.Equal(t, "amplop.search-account-removal", searchAccountRemovalWorkflow)
	assert.Equal(t, "amplop.search-rebuild", searchRebuildWorkflow)
	assert.Equal(t, "amplop.search-rebuild-schedule", searchRebuildScheduleWorkflow)
	assert.Equal(t, "amplop.search-member-rebuild", searchMemberRebuildWorkflow)
	assert.Equal(t, "amplop.search-rebuild.nightly", searchRebuildSchedule)
	assert.Equal(t, "amplop.search", searchQueue)
	assert.Equal(t, "amplop.search-rebuild", searchRebuildQueue)
	assert.Equal(t, []string{"index messages", "remove account", "list owners", "rebuild member"},
		[]string{indexMessagesStep, removeAccountStep, listOwnersStep, rebuildMemberStep})
	// A member's runs share a partition across releases, or two overlap.
	assert.Equal(t, "42", searchPartition(42))
	assert.JSONEq(t, `{"OwnerUserID":42,"MessageIDs":["bfd62c98-8013-4f82-b058-bb9a15f96d6d"]}`,
		encoded(SearchIndexingInput{OwnerUserID: 42, MessageIDs: []uuid.UUID{message}}))
	assert.JSONEq(t, `{"OwnerUserID":42,"AccountID":7}`, encoded(SearchAccountRemovalInput{OwnerUserID: 42, AccountID: 7}))
	assert.JSONEq(t, `{"OwnerUserID":42}`, encoded(searchMemberRebuildInput{OwnerUserID: 42}))
	assert.JSONEq(t, `{"Messages":3,"Leftovers":1,"Removed":false}`, encoded(search.Rebuilt{Messages: 3, Leftovers: 1}))
	assert.JSONEq(t, `{"Members":2,"Messages":3,"Leftovers":1,"Removed":1}`,
		encoded(SearchRebuildOutput{Members: 2, Messages: 3, Leftovers: 1, Removed: 1}))
}
