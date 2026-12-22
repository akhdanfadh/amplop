package mailjobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strconv"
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
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
)

// indexCall is one call a [scriptedIndex] took for an owner.
type indexCall struct {
	Method string // e.g. Delete
	Owner  int64
	IDs    []uuid.UUID // the messages written or deleted; none for a listing
}

// scriptedIndex stands in for Meilisearch: it answers what its fields say
// and records each write that names a message or an owner, and each listing
// of an owner's documents. A write for an owner in hold waits until its
// channel closes, then one for an owner in refuse fails as [search.Index]
// documents for a Meilisearch that does not answer.
type scriptedIndex struct {
	owners    []int64               // the owners it keeps documents for
	documents map[int64][]uuid.UUID // each owner's documents
	refuse    map[int64]bool
	hold      map[int64]chan struct{}

	mu     sync.Mutex
	fails  string // the method that fails for every owner, e.g. Owners
	taken  []indexCall
	listed int // how often its owners were listed
}

// failing makes method fail from now on, and every other one answer.
func (x *scriptedIndex) failing(method string) {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.fails = method
}

// answer returns the error of a Meilisearch that does not answer when
// method is the one that fails, or nil.
func (x *scriptedIndex) answer(method string) error {
	x.mu.Lock()
	defer x.mu.Unlock()
	if x.fails == method {
		return fmt.Errorf("scripted index: %w", search.ErrUnavailable)
	}
	return nil
}

// write records call, then answers it as the fields say.
func (x *scriptedIndex) write(ctx context.Context, call indexCall) error {
	x.mu.Lock()
	x.taken = append(x.taken, call)
	x.mu.Unlock()
	if gate, ok := x.hold[call.Owner]; ok {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if x.refuse[call.Owner] {
		return fmt.Errorf("scripted index: %w", search.ErrUnavailable)
	}
	return x.answer(call.Method)
}

// written returns how many writes it took so far.
func (x *scriptedIndex) written() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	writes := 0
	for _, call := range x.taken {
		if call.Method != "DocumentIDs" {
			writes++
		}
	}
	return writes
}

// ownersListed returns how often its owners were listed so far.
func (x *scriptedIndex) ownersListed() int {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.listed
}

// callsFor returns the calls for owner so far, in order, each as its method
// and how many messages it wrote or deleted, e.g. "Upsert 100".
func (x *scriptedIndex) callsFor(owner int64) []string {
	x.mu.Lock()
	defer x.mu.Unlock()
	var calls []string
	for _, call := range x.taken {
		if call.Owner == owner {
			calls = append(calls, fmt.Sprintf("%s %d", call.Method, len(call.IDs)))
		}
	}
	return calls
}

// calls returns the calls of method so far, in order.
func (x *scriptedIndex) calls(method string) []indexCall {
	x.mu.Lock()
	defer x.mu.Unlock()
	return slices.DeleteFunc(slices.Clone(x.taken), func(c indexCall) bool { return c.Method != method })
}

func (x *scriptedIndex) Prepare(context.Context) error { return nil }

func (x *scriptedIndex) Upsert(ctx context.Context, documents []search.Document) error {
	if len(documents) == 0 {
		return nil
	}
	ids := make([]uuid.UUID, len(documents))
	for n, document := range documents {
		ids[n] = document.ID
	}
	return x.write(ctx, indexCall{Method: "Upsert", Owner: documents[0].OwnerUserID.Int64(), IDs: ids})
}

func (x *scriptedIndex) Delete(ctx context.Context, owner memberid.ID, ids []uuid.UUID) error {
	if len(ids) == 0 {
		return nil
	}
	return x.write(ctx, indexCall{Method: "Delete", Owner: owner.Int64(), IDs: slices.Clone(ids)})
}

func (x *scriptedIndex) DeleteAccount(ctx context.Context, owner memberid.ID, _ int64) error {
	return x.write(ctx, indexCall{Method: "DeleteAccount", Owner: owner.Int64()})
}

func (x *scriptedIndex) DeleteOwner(ctx context.Context, owner memberid.ID) error {
	return x.write(ctx, indexCall{Method: "DeleteOwner", Owner: owner.Int64()})
}

func (x *scriptedIndex) Search(context.Context, memberid.ID, search.Query) (search.Result, error) {
	return search.Result{}, errors.New("scripted index: a job searched")
}

func (x *scriptedIndex) Owners(context.Context) ([]memberid.ID, error) {
	x.mu.Lock()
	x.listed++
	x.mu.Unlock()
	return memberIDs(x.owners), x.answer("Owners")
}

func (x *scriptedIndex) DocumentIDs(_ context.Context, owner memberid.ID) ([]uuid.UUID, error) {
	x.mu.Lock()
	x.taken = append(x.taken, indexCall{Method: "DocumentIDs", Owner: owner.Int64()})
	x.mu.Unlock()
	return slices.Clone(x.documents[owner.Int64()]), x.answer("DocumentIDs")
}

// memberIDs returns the members' IDs whose values are numbers.
func memberIDs(numbers []int64) []memberid.ID {
	ids := make([]memberid.ID, len(numbers))
	for n, number := range numbers {
		ids[n] = memberid.From(number)
	}
	return ids
}

// searchServices returns the jobs' services with search's built on the
// database at url and index, as package mail builds them.
func searchServices(t *testing.T, url string, index search.Index) Services {
	t.Helper()
	built, _ := syncServices(t, url)
	pool, err := postgres.Open(t.Context(), databaseSettings(url), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	db := mailstore.New(pool, nil)

	indexer := search.NewIndexer(index, db, built.MessageContent)
	return Services{SearchIndex: indexer, SearchRebuild: search.NewRebuild(index, db, indexer)}
}

// launchSearch launches a worker on url that keeps index, retrying as waits
// says, and shuts it down when the test ends.
func launchSearch(t *testing.T, url string, index search.Index, waits Waits) *dbosutil.Worker {
	t.Helper()
	worker, err := newWorker(url, "worker", searchServices(t, url, index), waits, discard)
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	t.Cleanup(func() { assert.NoError(t, worker.Shutdown()) })
	return worker
}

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

func (f *fakeSearch) Index(_ context.Context, owner memberid.ID, ids []uuid.UUID) error {
	f.record(searchCall{Owner: owner.Int64(), IDs: slices.Clone(ids)})
	return f.err
}

func (f *fakeSearch) RemoveAccount(_ context.Context, owner memberid.ID, accountID int64) error {
	f.record(searchCall{Owner: owner.Int64(), AccountID: accountID})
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
		dbos.WithEnqueueQueuePartitionKey(searchPartition(memberid.From(owner))))
	require.NoError(t, err)
	return handle
}

// enqueueRemoval queues the removal of owner's account from the index in
// owner's partition, as the client does.
func enqueueRemoval(t *testing.T, worker *dbosutil.Worker, owner, account int64) dbos.WorkflowHandle[struct{}] {
	t.Helper()
	handle, err := dbos.Enqueue[struct{}](worker.Context(), searchQueue, searchAccountRemovalWorkflow,
		SearchAccountRemovalInput{OwnerUserID: owner, AccountID: account},
		dbos.WithEnqueueQueuePartitionKey(searchPartition(memberid.From(owner))))
	require.NoError(t, err)
	return handle
}

// refuseInsert makes the database refuse every row of table whose column
// holds value, with the error "insert rejected".
func refuseInsert(t *testing.T, conn *pgx.Conn, table, column, value string) {
	t.Helper()
	_, err := conn.Exec(t.Context(), `CREATE FUNCTION reject_insert() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'insert rejected'; END $$`)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "CREATE TRIGGER reject_insert BEFORE INSERT ON "+table+" FOR EACH ROW WHEN (NEW."+column+" = '"+value+"') EXECUTE FUNCTION reject_insert()")
	require.NoError(t, err)
}

// newIDs returns n new message IDs.
func newIDs(n int) []uuid.UUID {
	ids := make([]uuid.UUID, n)
	for i := range ids {
		ids[i] = uuid.New()
	}
	return ids
}

// A run takes its messages 100 at a time ([search.BatchSize]), in order,
// each batch a step of its own, and returns how many it took. Storage has
// none of these messages, so the index sees each batch as a delete.
func TestSearchIndexing(t *testing.T) {
	// Given a worker that keeps an index.
	index := &scriptedIndex{}
	worker := launchSearch(t, postgrestest.Migrated(t), index, DefaultWaits())
	ids := newIDs(250)

	// When it runs a member's 250 messages.
	handle := enqueueIndexing(t, worker, 7, ids)
	indexed, err := handle.GetResult(dbos.WithHandleTimeout(wait))

	// Then the index got them in three batches.
	require.NoError(t, err)
	assert.Equal(t, 250, indexed)
	assert.Equal(t, []indexCall{
		{Method: "Delete", Owner: 7, IDs: ids[:100]},
		{Method: "Delete", Owner: 7, IDs: ids[100:200]},
		{Method: "Delete", Owner: 7, IDs: ids[200:]},
	}, index.calls("Delete"))
	steps, err := dbos.GetWorkflowSteps(worker.Context(), handle.GetWorkflowID())
	require.NoError(t, err)
	assert.Len(t, steps, 3)
}

// An index that keeps failing is retried as the policy says, then the run
// fails and is logged.
func TestSearchIndexingGivesUp(t *testing.T) {
	// Given an index that refuses the member's writes.
	index := &scriptedIndex{refuse: map[int64]bool{7: true}}
	worker, logs := loggedWorker(t, postgrestest.Migrated(t), index)

	// When a run writes to it.
	_, err := enqueueIndexing(t, worker, 7, newIDs(1)).GetResult(dbos.WithHandleTimeout(wait))
	require.NoError(t, worker.Shutdown())

	// Then the run fails with the index's error, after every try.
	require.ErrorContains(t, err, search.ErrUnavailable.Error())
	assert.Len(t, index.calls("Delete"), 8, "the first attempt and 7 retries")
	assert.Contains(t, logs.String(), `msg="search indexing failed" user_id=7`)
}

// The removal of an account from an index that keeps failing is retried as
// the policy says, then the run fails and is logged.
func TestSearchAccountRemovalGivesUp(t *testing.T) {
	// Given an index that refuses the member's writes.
	index := &scriptedIndex{refuse: map[int64]bool{7: true}}
	worker, logs := loggedWorker(t, postgrestest.Migrated(t), index)

	// When a run removes an account from it.
	_, err := enqueueRemoval(t, worker, 7, 21).GetResult(dbos.WithHandleTimeout(wait))
	require.NoError(t, worker.Shutdown())

	// Then the run fails with the index's error, after every try.
	require.ErrorContains(t, err, search.ErrUnavailable.Error())
	assert.Len(t, index.calls("DeleteAccount"), 8, "the first attempt and 7 retries")
	assert.Contains(t, logs.String(), `msg="search account removal failed" user_id=7 account_id=21`)
}

// loggedWorker launches a worker on url that keeps index, with the
// policy's retries a millisecond apart, and returns it and its log, to read
// once the test has shut the worker down.
func loggedWorker(t *testing.T, url string, index *scriptedIndex) (*dbosutil.Worker, *bytes.Buffer) {
	t.Helper()
	waits := DefaultWaits()
	waits.SearchRetries = quick(waits.SearchRetries)
	var logs bytes.Buffer
	worker, err := newWorker(url, "worker", searchServices(t, url, index), waits, slog.New(slog.NewTextHandler(&logs, nil)))
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	return worker, &logs
}

// Search writes are retried 7 more times, waiting 1, 2, 4, 8, then 15
// minutes three times: the "about an hour" of the backend README.
func TestSearchRetryPolicy(t *testing.T) {
	assert.Equal(t, dbosutil.Retries{Attempts: 7, Base: time.Minute, Ceiling: 15 * time.Minute}, DefaultWaits().SearchRetries)
}

// An account removal removes the account from its member's index.
func TestSearchAccountRemoval(t *testing.T) {
	index := &fakeSearch{}
	worker := searchWorker(t, postgrestest.Migrated(t), index, DefaultWaits())

	handle, err := dbos.Enqueue[struct{}](worker.Context(), searchQueue, searchAccountRemovalWorkflow,
		SearchAccountRemovalInput{OwnerUserID: 7, AccountID: 21},
		dbos.WithEnqueueQueuePartitionKey(searchPartition(memberid.From(7))))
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

	run := queuedRun{searchQueue, searchPartition(memberid.From(member))}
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
	assert.Equal(t, []queuedRun{{searchQueue, searchPartition(memberid.From(member))}}, queuedRuns(t, url, searchAccountRemovalWorkflow))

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

func (f *fakeRebuild) Owners(context.Context) ([]memberid.ID, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listed++
	return memberIDs(f.owners), nil
}

func (f *fakeRebuild) Owner(ctx context.Context, member memberid.ID) (search.Rebuilt, error) {
	owner := member.Int64()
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

// saveMessages saves n messages, whose bodies are not stored, in a new
// account of the stack's administrator, and returns the administrator's ID.
func saveMessages(t *testing.T, db *mailstore.DB, conn *pgx.Conn, n int) int64 {
	t.Helper()
	saved := make([]mailsync.Message, n)
	for i := range saved {
		id := strconv.Itoa(i + 1)
		saved[i] = mailsync.Message{ProviderID: "m" + id, ThreadID: "t" + id, InternalDate: time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC), Version: 1}
	}
	account, err := connectAdmin(t, db, conn)
	require.NoError(t, err)
	_, err = db.UpdateSyncedMail(t.Context(), account.ID, func(mailsync.SyncState) (mailsync.Change, error) {
		return mailsync.Change{
			State:     mailsync.SyncState{Status: mailsync.StatusRunning, Position: "1", Generation: 1},
			Mailboxes: []mailsync.Mailbox{},
			Saved:     saved,
		}, nil
	})
	require.NoError(t, err)
	return account.UserID.Int64()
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

// A rebuild runs each owner in their own partition of the search queue, so
// never beside their indexing, and returns what the owners' rebuilds did,
// summed. It lists a member's documents before it writes any, then writes the
// member's messages, and then the leftovers, only the documents of messages
// storage does not have, each 100 at a time ([search.BatchSize]).
func TestSearchRebuildRun(t *testing.T) {
	// Given a member with 101 messages, whose index holds two of them and 250
	// documents of no message, and the indexes of two owners who are no
	// members.
	db, conn, url := clientStack(t)
	member, leftovers := saveMessages(t, db, conn, 101), newIDs(250)
	rows, err := conn.Query(t.Context(), "SELECT id FROM messages LIMIT 2")
	require.NoError(t, err)
	indexed, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	require.NoError(t, err)
	index := &scriptedIndex{owners: []int64{member, 8, 9}, documents: map[int64][]uuid.UUID{member: slices.Concat(indexed, leftovers)}}
	launchSearch(t, url, index, DefaultWaits())

	// When a rebuild is asked for.
	output, err := newRebuildClient(t, url).RebuildSearch(t.Context(), wait)

	// Then it sums the three, each run in its owner's partition.
	require.NoError(t, err)
	assert.Equal(t, SearchRebuildOutput{Members: 3, Messages: 101, Leftovers: 250, Removed: 2}, output)
	assert.Equal(t, []queuedRun{{searchQueue, searchPartition(memberid.From(member))}, {searchQueue, "8"}, {searchQueue, "9"}}, queuedRuns(t, url, searchMemberRebuildWorkflow))
	assert.Equal(t, []string{
		"Upsert 100", "Upsert 1", // the run that saving the messages queued
		"DocumentIDs 0", "Upsert 100", "Upsert 1", "Delete 100", "Delete 100", "Delete 50",
	}, index.callsFor(member))
	assert.Equal(t, []indexCall{
		{Method: "Delete", Owner: member, IDs: leftovers[:100]},
		{Method: "Delete", Owner: member, IDs: leftovers[100:200]},
		{Method: "Delete", Owner: member, IDs: leftovers[200:]},
	}, index.calls("Delete"))
	assert.ElementsMatch(t, []indexCall{{Method: "DeleteOwner", Owner: 8}, {Method: "DeleteOwner", Owner: 9}}, index.calls("DeleteOwner"))
}

// An index that fails any call a rebuild makes fails the rebuild, rather
// than leave a member's index short without a word. The rows run in order on
// one worker.
func TestSearchRebuildIndexFails(t *testing.T) {
	// Given a member with one message, whose index holds a document of no
	// message.
	db, conn, url := clientStack(t)
	member := saveMessages(t, db, conn, 1)
	index := &scriptedIndex{owners: []int64{member}, documents: map[int64][]uuid.UUID{member: newIDs(1)}}
	waits := DefaultWaits()
	waits.SearchRetries = quick(waits.SearchRetries)
	launchSearch(t, url, index, waits)
	client := newRebuildClient(t, url)

	for _, c := range []struct{ method, want string }{
		{"Owners", search.ErrUnavailable.Error()},
		{"DocumentIDs", "search rebuild failed for 1 of 1 members"},
		{"Upsert", "search rebuild failed for 1 of 1 members"},
		{"Delete", "search rebuild failed for 1 of 1 members"},
	} {
		t.Run(c.method, func(t *testing.T) {
			index.failing(c.method)

			// When a rebuild runs.
			_, err := client.RebuildSearch(t.Context(), wait)

			// Then it says so.
			require.ErrorContains(t, err, c.want)
			if c.method == "Owners" {
				assert.Equal(t, 8, index.ownersListed(), "the first attempt and 7 retries")
			}
		})
	}
}

// A run whose read of the database fails fails, and writes nothing to the
// index: a member's mail that could not be read is not mail that is gone. The
// rows run in order on one worker, each putting back what it renamed.
func TestSearchReadFails(t *testing.T) {
	// Given a member with one message, which a worker has indexed.
	db, conn, url := clientStack(t)
	member := saveMessages(t, db, conn, 1)
	var message uuid.UUID
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM messages").Scan(&message))
	index := &scriptedIndex{}
	waits := DefaultWaits()
	waits.SearchRetries = quick(waits.SearchRetries)
	worker := launchSearch(t, url, index, waits)
	require.Eventually(t, func() bool { return index.written() == 1 }, wait, 20*time.Millisecond)
	client := newRebuildClient(t, url)
	rebuildAll := func(t *testing.T) error {
		_, err := client.RebuildSearch(t.Context(), wait)
		return err
	}
	rebuildMember := func(t *testing.T) error {
		handle, err := dbos.Enqueue[search.Rebuilt](worker.Context(), searchQueue, searchMemberRebuildWorkflow, searchMemberRebuildInput{OwnerUserID: member},
			dbos.WithEnqueueQueuePartitionKey(searchPartition(memberid.From(member))))
		require.NoError(t, err)
		_, err = handle.GetResult(dbos.WithHandleTimeout(wait))
		return err
	}
	indexMessage := func(t *testing.T) error {
		_, err := enqueueIndexing(t, worker, member, []uuid.UUID{message}).GetResult(dbos.WithHandleTimeout(wait))
		return err
	}

	for _, c := range []struct {
		name, kind, relation string
		run                  func(*testing.T) error
		want                 string
	}{
		{"the members to rebuild", "VIEW", "members", rebuildAll, "list members"},
		{"whether the member exists", "VIEW", "members", rebuildMember, "check member"},
		{"the member's messages", "TABLE", "messages", rebuildMember, "list messages"},
		{"the messages to index", "TABLE", "message_parts", indexMessage, "read messages to index"},
	} {
		t.Run(c.name, func(t *testing.T) {
			rename := func(from, to string) {
				_, err := conn.Exec(t.Context(), "ALTER "+c.kind+" "+from+" RENAME TO "+to)
				require.NoError(t, err)
			}
			rename(c.relation, "gone")

			// When the run reads it.
			err := c.run(t)
			rename("gone", c.relation)

			// Then the run failed there, and the index is as it was.
			require.ErrorContains(t, err, c.want)
			assert.Equal(t, 1, index.written(), "the write before")
		})
	}
}

// Indexing a message whose body is not stored reads no parts, a read saved for
// each message of a first sync: it succeeds where that read would fail.
func TestSearchIndexingWithoutParts(t *testing.T) {
	// Given a message without parts, in a database that cannot list any.
	db, conn, url := clientStack(t)
	member := saveMessages(t, db, conn, 1)
	var message uuid.UUID
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM messages").Scan(&message))
	_, err := conn.Exec(t.Context(), "ALTER TABLE message_parts RENAME COLUMN charset TO gone")
	require.NoError(t, err)
	index := &scriptedIndex{}
	waits := DefaultWaits()
	waits.SearchRetries = quick(waits.SearchRetries)
	worker := launchSearch(t, url, index, waits)

	// When a run indexes it.
	_, err = enqueueIndexing(t, worker, member, []uuid.UUID{message}).GetResult(dbos.WithHandleTimeout(wait))

	// Then the index has it, from the run that saving it queued and from this.
	require.NoError(t, err)
	saved := indexCall{Method: "Upsert", Owner: member, IDs: []uuid.UUID{message}}
	assert.Equal(t, []indexCall{saved, saved}, index.calls("Upsert"))
}

// A rebuild whose runs cannot be saved fails, whether the client cannot save
// the rebuild or the rebuild cannot save a member's run.
func TestSearchRebuildNotSaved(t *testing.T) {
	for _, c := range []struct{ name, workflow, want string }{
		{"the rebuild", searchRebuildWorkflow, "queue the search rebuild"},
		{"a member's run", searchMemberRebuildWorkflow, "insert rejected"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a database that refuses the run.
			url := postgrestest.Migrated(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, conn.Close(context.Background())) })
			refuseInsert(t, conn, "dbos.workflow_status", "name", c.workflow)
			index := &scriptedIndex{owners: []int64{7}}
			launchSearch(t, url, index, DefaultWaits())

			// When a rebuild is asked for.
			_, err = newRebuildClient(t, url).RebuildSearch(t.Context(), wait)

			// Then it fails with the database's error, not as one still going on.
			require.ErrorContains(t, err, c.want)
			require.ErrorContains(t, err, "insert rejected")
			assert.NotContains(t, err.Error(), "stopped")
			assert.Zero(t, runs(t, conn, c.workflow))
			assert.Zero(t, index.written())
		})
	}
}

// A worker that cannot save the nightly rebuild's schedule does not start,
// rather than run without the nightly repair.
func TestSearchScheduleNotSaved(t *testing.T) {
	// Given a database that refuses the schedule.
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, conn.Close(context.Background())) })
	refuseInsert(t, conn, "dbos.workflow_schedules", "schedule_name", searchRebuildSchedule)

	// When a worker registers search's jobs.
	_, err = newWorker(url, "worker", searchServices(t, url, &scriptedIndex{}), DefaultWaits(), discard)

	// Then it fails with the database's error.
	require.ErrorContains(t, err, "insert rejected")
}

// A member whose rebuild keeps failing fails the rebuild, naming them, but
// only once the other members' rebuilds have ended: 9 is held until 8 has
// failed, then fails too, so the error names both only if the rebuild
// waited for 9. The log names them too.
func TestSearchRebuildFails(t *testing.T) {
	// Given the indexes of three owners, two of which refuse writes, one
	// only once it is released.
	url := postgrestest.Migrated(t)
	release := make(chan struct{})
	index := &scriptedIndex{
		owners: []int64{7, 8, 9},
		refuse: map[int64]bool{8: true, 9: true},
		hold:   map[int64]chan struct{}{9: release},
	}
	worker, logs := loggedWorker(t, url, index)
	client := newRebuildClient(t, url)

	// When a rebuild runs, and the held one goes on once 8's has failed.
	done := make(chan error, 1)
	go func() {
		_, err := client.RebuildSearch(t.Context(), wait)
		done <- err
	}()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		failed, err := dbos.ListWorkflows(worker.Context(), dbos.WithFilterName(searchMemberRebuildWorkflow), dbos.WithFilterStatus(dbos.WorkflowStatusError))
		require.NoError(c, err)
		require.Len(c, failed, 1)
		assert.Equal(c, searchPartition(memberid.From(8)), failed[0].QueuePartitionKey)
	}, wait, 20*time.Millisecond, "8's rebuild fails")
	close(release)
	err := postgrestest.Receive(t, done)
	require.NoError(t, worker.Shutdown())

	// Then the error and the log name both, each tried as the policy says.
	require.ErrorContains(t, err, "search rebuild failed for 2 of 3 members, user IDs [8 9]")
	assert.Contains(t, logs.String(), `msg="search rebuild failed" user_ids="[8 9]"`)
	assert.Contains(t, logs.String(), `msg="search member rebuild failed" user_id=8 err=`)
	tries := map[int64]int{}
	for _, call := range index.calls("DeleteOwner") {
		tries[call.Owner]++
	}
	assert.Equal(t, map[int64]int{7: 1, 8: 8, 9: 8}, tries, "the first attempt and 7 retries of 8 and 9")
}

// A client that stops waiting says so, and the rebuild goes on in the
// worker.
func TestSearchRebuildStopsWaiting(t *testing.T) {
	// Given a rebuild the index holds.
	url := postgrestest.Migrated(t)
	release := make(chan struct{})
	index := &scriptedIndex{owners: []int64{7}, hold: map[int64]chan struct{}{7: release}}
	worker := launchSearch(t, url, index, DefaultWaits())

	// When the client gives up while the index holds it.
	client := newRebuildClient(t, url)
	ctx, giveUp := context.WithCancel(t.Context())
	defer giveUp()
	done := make(chan error, 1)
	go func() {
		// An hour, so only the client's own end stops the wait.
		_, err := client.RebuildSearch(ctx, time.Hour)
		done <- err
	}()
	require.Eventually(t, func() bool { return len(index.calls("DeleteOwner")) == 1 }, wait, 20*time.Millisecond)
	giveUp()
	err := postgrestest.Receive(t, done)
	close(release)

	// Then the client says so, and the rebuild still succeeds.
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

// A worker that stops while an indexing run and an account's removal write
// logs neither as failed: both are saved, and resume on its next start.
func TestSearchStopped(t *testing.T) {
	// Given a run of each, held by the index.
	gate := make(chan struct{})
	index := &scriptedIndex{hold: map[int64]chan struct{}{7: gate, 8: gate}}
	worker, logs := loggedWorker(t, postgrestest.Migrated(t), index)
	enqueueIndexing(t, worker, 7, newIDs(1))
	enqueueRemoval(t, worker, 8, 21)
	require.Eventually(t, func() bool { return index.written() == 2 }, wait, 20*time.Millisecond)

	// When the worker stops.
	require.NoError(t, worker.Shutdown())

	// Then the log says neither failed.
	assert.NotContains(t, logs.String(), "search indexing failed")
	assert.NotContains(t, logs.String(), "search account removal failed")
}

// A worker that stops during a member's rebuild repeats that member whole
// when it starts again, and the rebuild of every member keeps the owners
// it listed and the members' runs it queued. The stop is logged as no failure.
func TestSearchRebuildResumes(t *testing.T) {
	url := postgrestest.Migrated(t)

	// Given a worker that stops while a member's rebuild runs.
	held := &scriptedIndex{owners: []int64{7}, hold: map[int64]chan struct{}{7: make(chan struct{})}}
	first, logs := loggedWorker(t, url, held)
	handle, err := dbos.Enqueue[SearchRebuildOutput](first.Context(), searchRebuildQueue, searchRebuildWorkflow, struct{}{})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return len(held.calls("DeleteOwner")) == 1 }, wait, 20*time.Millisecond)
	require.NoError(t, first.Shutdown())
	assert.NotContains(t, logs.String(), "rebuild failed")

	// When it starts again with the same ID, with another owner since.
	index := &scriptedIndex{owners: []int64{7, 8}}
	second := launchSearch(t, url, index, DefaultWaits())
	resumed, err := dbos.RetrieveWorkflow[SearchRebuildOutput](second.Context(), handle.GetWorkflowID())
	require.NoError(t, err)
	output, err := resumed.GetResult(dbos.WithHandleTimeout(wait))

	// Then the member is rebuilt again, whole, and only that member.
	require.NoError(t, err)
	assert.Equal(t, SearchRebuildOutput{Members: 1, Removed: 1}, output)
	assert.Equal(t, []indexCall{{Method: "DeleteOwner", Owner: 7}}, index.calls("DeleteOwner"))
	assert.Zero(t, index.ownersListed(), "the owners listed before the stop are kept")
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
	assert.Equal(t, "42", searchPartition(memberid.From(42)))
	assert.JSONEq(t, `{"OwnerUserID":42,"MessageIDs":["bfd62c98-8013-4f82-b058-bb9a15f96d6d"]}`,
		encoded(SearchIndexingInput{OwnerUserID: 42, MessageIDs: []uuid.UUID{message}}))
	assert.JSONEq(t, `{"OwnerUserID":42,"AccountID":7}`, encoded(SearchAccountRemovalInput{OwnerUserID: 42, AccountID: 7}))
	assert.JSONEq(t, `{"OwnerUserID":42}`, encoded(searchMemberRebuildInput{OwnerUserID: 42}))
	assert.JSONEq(t, `{"Messages":3,"Leftovers":1,"Removed":false}`, encoded(search.Rebuilt{Messages: 3, Leftovers: 1}))
	assert.JSONEq(t, `{"Members":2,"Messages":3,"Leftovers":1,"Removed":1}`,
		encoded(SearchRebuildOutput{Members: 2, Messages: 3, Leftovers: 1, Removed: 1}))
}
