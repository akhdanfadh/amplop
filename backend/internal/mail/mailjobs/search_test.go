package mailjobs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"iter"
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
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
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
	listHold  chan struct{} // if set, the listing of its owners waits until it closes
	// upserting, if set, is called with the messages an upsert took so far,
	// after each one.
	upserting func(ids []uuid.UUID)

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

func (x *scriptedIndex) Upsert(ctx context.Context, owner memberid.ID, documents iter.Seq2[search.Document, error]) error {
	var ids []uuid.UUID
	for document, err := range documents {
		if err != nil {
			return err
		}
		ids = append(ids, document.ID)
		if x.upserting != nil {
			x.upserting(ids)
		}
		if x.answer("Upsert") != nil {
			break // as Meilisearch's connector reads no further once a batch failed
		}
	}
	if len(ids) == 0 {
		return nil
	}
	return x.write(ctx, indexCall{Method: "Upsert", Owner: owner.Int64(), IDs: ids})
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

func (x *scriptedIndex) Owners(ctx context.Context) ([]memberid.ID, error) {
	x.mu.Lock()
	x.listed++
	x.mu.Unlock()
	if x.listHold != nil {
		select {
		case <-x.listHold:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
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

// launchSearch launches a worker on url that keeps index, retrying as waits
// says, and shuts it down when the test ends.
func launchSearch(t *testing.T, url string, index search.Index, waits Waits) *dbosutil.Worker {
	t.Helper()
	s, _ := newServices(t, url, noGmailClient(), index)
	return launchWorker(t, url, s, waits)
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
	s, _ := newServices(t, url, noGmailClient(), index)
	worker, err := newWorker(url, "worker", s, waits, slog.New(slog.NewTextHandler(&logs, nil)))
	require.NoError(t, err)
	require.NoError(t, worker.Launch())
	return worker, &logs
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
// partition.
func TestClientSearchIndexing(t *testing.T) {
	s := newContentStack(t)
	var member int64
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT user_id FROM connected_accounts WHERE id = $1", s.account).Scan(&member))
	require.NotEqual(t, member, s.account, "a run keyed by the account would pass")

	queued := queuedRuns(t, s.url, searchIndexingWorkflow)

	run := queuedRun{searchQueue, searchPartition(memberid.From(member))}
	assert.Equal(t, []queuedRun{run, run}, queued)
}

// A disconnect saves the removal of the account's messages from the
// search index on the search queue, in the member's partition.
func TestClientSearchAccountRemoval(t *testing.T) {
	// Given a member's connected account, through storage that saves
	// workflows with a Client.
	db, conn, url := clientStack(t)
	account, err := connectAdmin(t, db, conn)
	require.NoError(t, err)
	member := account.UserID.Int64()
	require.NotEqual(t, member, account.ID, "a run keyed by the account would pass")

	// When the member disconnects it.
	_, err = db.DeleteConnectedAccount(t.Context(), account.UserID, account.ID, keepCredential)
	require.NoError(t, err)

	// Then one removal is saved in the member's partition.
	assert.Equal(t, []queuedRun{{searchQueue, searchPartition(memberid.From(member))}}, queuedRuns(t, url, searchAccountRemovalWorkflow))
}

// A write to one message of a thread asks the index for every message of
// that thread, whose documents hold their conversation's places, and for no
// other thread's.
func TestSearchIndexingThread(t *testing.T) {
	// Given an account that holds a thread of two messages and another of
	// one, all indexed.
	db, conn, url := clientStack(t)
	account, err := connectAdmin(t, db, conn)
	require.NoError(t, err)
	write := func(change mailsync.Change) {
		t.Helper()
		change.State = mailsync.SyncState{Status: mailsync.StatusRunning, Position: "1", Generation: 1}
		_, err := db.UpdateSyncedMail(t.Context(), account.ID, func(mailsync.SyncState) (mailsync.Change, error) { return change, nil })
		require.NoError(t, err)
	}
	at := time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC)
	write(mailsync.Change{Mailboxes: []mailsync.Mailbox{}, Saved: []mailsync.Message{
		{ProviderID: "m1", ThreadID: "t1", InternalDate: at, Version: 1},
		{ProviderID: "m2", ThreadID: "t1", InternalDate: at, Version: 1},
		{ProviderID: "m3", ThreadID: "t2", InternalDate: at, Version: 1},
	}})
	rows, err := conn.Query(t.Context(), "SELECT id FROM messages WHERE provider_thread_id = 't1'")
	require.NoError(t, err)
	thread, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	require.NoError(t, err)
	require.Len(t, thread, 2)
	index := &scriptedIndex{}
	launchSearch(t, url, index, DefaultWaits())
	require.Eventually(t, func() bool { return index.written() == 1 }, wait, 20*time.Millisecond)

	// When a sync write changes one message of the first thread.
	write(mailsync.Change{Updated: []mailsync.MessageUpdate{{ProviderID: "m1", Seen: true, Version: 2}}})
	require.Eventually(t, func() bool { return index.written() == 2 }, wait, 20*time.Millisecond)

	// Then the index is asked for that thread's two messages alone.
	upserts := index.calls("Upsert")
	require.Len(t, upserts, 2)
	assert.ElementsMatch(t, thread, upserts[1].IDs)
}

// Content stored again for a message whose parts are saved, e.g. after the
// store lost it, and a body the provider sent apart, each ask the index for
// their own message alone.
func TestSearchIndexingContent(t *testing.T) {
	html := messagecontent.Part{MediaType: "text/html", Kind: messagecontent.KindText}
	tests := map[string]func(ctx context.Context, db *mailstore.DB, account int64, message uuid.UUID) error{
		"content stored again": func(ctx context.Context, db *mailstore.DB, account int64, message uuid.UUID) error {
			_, err := db.SaveMessageParts(ctx, account, message, html)
			return err
		},
		"a body that arrives apart": func(ctx context.Context, db *mailstore.DB, account int64, message uuid.UUID) error {
			_, err := db.SavePartBlob(ctx, account, message, []int{}, uuid.New())
			return err
		},
	}
	for name, save := range tests {
		t.Run(name, func(t *testing.T) {
			// Given two messages whose parts are saved, neither with a stored
			// body, and the search runs those saves queued deleted.
			db, conn, url := clientStack(t)
			saveMessages(t, db, conn, 2)
			var account int64
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM connected_accounts").Scan(&account))
			rows, err := conn.Query(t.Context(), "SELECT id FROM messages")
			require.NoError(t, err)
			messages, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
			require.NoError(t, err)
			require.Len(t, messages, 2)
			for _, message := range messages {
				_, err := db.SaveMessageParts(t.Context(), account, message, html)
				require.NoError(t, err)
			}
			_, err = conn.Exec(t.Context(), "DELETE FROM dbos.workflow_status WHERE name = $1", searchIndexingWorkflow)
			require.NoError(t, err)

			// When the first one's content is saved, and a worker runs the job
			// this write saved.
			require.NoError(t, save(t.Context(), db, account, messages[0]))
			// This stack has no content store, so no part may name a body to
			// read.
			_, err = conn.Exec(t.Context(), "DELETE FROM message_parts")
			require.NoError(t, err)
			index := &scriptedIndex{}
			launchSearch(t, url, index, DefaultWaits())
			require.Eventually(t, func() bool { return index.written() == 1 }, wait, 20*time.Millisecond)

			// Then the index is asked for that message alone.
			upserts := index.calls("Upsert")
			require.Len(t, upserts, 1)
			assert.Equal(t, []uuid.UUID{messages[0]}, upserts[0].IDs)
		})
	}
}

// runs counts the saved runs of the workflow name.
func runs(t *testing.T, conn *pgx.Conn, name string) int {
	t.Helper()
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM dbos.workflow_status WHERE name = $1", name).Scan(&count))
	return count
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

// A rebuild runs each owner in their own partition of the search queue, so
// never beside their indexing, and returns what the owners' rebuilds did,
// summed. It lists a member's documents before it writes any, then writes the
// member's messages, and then the leftovers, only the documents of messages
// storage does not have, each in one write. Its run records its steps in the
// order an older release's run resumes by
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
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
	worker := launchSearch(t, url, index, DefaultWaits())

	// When a rebuild is asked for.
	output, err := newRebuildClient(t, url).RebuildSearch(t.Context(), wait)

	// Then it sums the three, each run in its owner's partition.
	require.NoError(t, err)
	assert.Equal(t, SearchRebuildOutput{Members: 3, Messages: 101, Leftovers: 250, Removed: 2}, output)
	assert.Equal(t, []queuedRun{{searchQueue, searchPartition(memberid.From(member))}, {searchQueue, "8"}, {searchQueue, "9"}}, queuedRuns(t, url, searchMemberRebuildWorkflow))
	assert.Equal(t, []string{
		"Upsert 100", "Upsert 1", // the run that saving the messages queued
		"DocumentIDs 0", "Upsert 101", "Delete 250",
	}, index.callsFor(member))
	assert.Equal(t, []indexCall{{Method: "Delete", Owner: member, IDs: leftovers}}, index.calls("Delete"))
	assert.ElementsMatch(t, []indexCall{{Method: "DeleteOwner", Owner: 8}, {Method: "DeleteOwner", Owner: 9}}, index.calls("DeleteOwner"))
	// And its own run listed the owners first, then recorded DBOS's steps
	// alone: for each owner the run it queued and the result it read, before
	// the next.
	rebuilds, err := dbos.ListWorkflows(worker.Context(), dbos.WithFilterName(searchRebuildWorkflow))
	require.NoError(t, err)
	require.Len(t, rebuilds, 1)
	steps, err := dbos.GetWorkflowSteps(worker.Context(), rebuilds[0].ID)
	require.NoError(t, err)
	require.Len(t, steps, 1+3*2)
	names := make([]string, len(steps))
	for n, step := range steps {
		require.Equal(t, n, step.StepID)
		names[n] = step.StepName
	}
	// DBOS documents no names for its own steps, so only which are alike
	// counts.
	enqueue, result := names[1], names[2]
	assert.NotEqual(t, enqueue, result)
	assert.Equal(t, []string{"list owners", enqueue, result, enqueue, result, enqueue, result}, names)
}

// A nightly run rebuilds every member while its night is the newest, however
// late it starts, and none once the next night has overtaken it
// ([searchRebuildPeriod]), so of the late runs DBOS starts together, only
// one works. The rows run on one worker.
func TestSearchRebuildLate(t *testing.T) {
	// Given a member with one message.
	db, conn, url := clientStack(t)
	member := saveMessages(t, db, conn, 1)
	worker := launchSearch(t, url, &scriptedIndex{owners: []int64{member}}, DefaultWaits())

	for _, c := range []struct {
		name string
		late time.Duration
		want SearchRebuildOutput
	}{
		{"a run 23 hours late rebuilds the member", 23 * time.Hour, SearchRebuildOutput{Members: 1, Messages: 1}},
		{"a run 24 hours late rebuilds none", 24 * time.Hour, SearchRebuildOutput{}},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := runs(t, conn, searchMemberRebuildWorkflow)

			// When the schedule's workflow runs that late.
			handle, err := dbos.Enqueue[SearchRebuildOutput](worker.Context(), searchRebuildQueue, searchRebuildScheduleWorkflow,
				dbos.ScheduledWorkflowInput{ScheduledTime: microtime.Now().Add(-c.late)})
			require.NoError(t, err)
			output, err := handle.GetResult(dbos.WithHandleTimeout(wait))

			// Then it succeeds, with a run for each member it rebuilt.
			require.NoError(t, err)
			assert.Equal(t, c.want, output)
			assert.Equal(t, c.want.Members, runs(t, conn, searchMemberRebuildWorkflow)-before)
		})
	}
}

// A rebuild reads a mailbox from storage 100 messages at a time
// ([search.BatchSize]), each once the index took those before, so it never
// holds the whole mailbox: a message deleted by then is deleted from the
// index, not written to it.
func TestSearchRebuildReadsInBatches(t *testing.T) {
	// Given a member with one message more than one read takes, which is
	// deleted once the index took all of the first read, and no other run.
	db, conn, url := clientStack(t)
	member := saveMessages(t, db, conn, search.BatchSize+1)
	_, err := conn.Exec(t.Context(), "DELETE FROM dbos.workflow_status WHERE name = $1", searchIndexingWorkflow)
	require.NoError(t, err)
	var deleteErr error
	index := &scriptedIndex{owners: []int64{member}, upserting: func(ids []uuid.UUID) {
		if len(ids) == search.BatchSize {
			_, deleteErr = conn.Exec(t.Context(), "DELETE FROM messages WHERE id <> ALL($1)", ids)
		}
	}}
	launchSearch(t, url, index, DefaultWaits())

	// When a rebuild is asked for.
	_, err = newRebuildClient(t, url).RebuildSearch(t.Context(), wait)

	// Then it had not read that message before.
	require.NoError(t, err)
	require.NoError(t, deleteErr)
	assert.Equal(t, []string{"DocumentIDs 0", "Upsert 100", "Delete 1"}, index.callsFor(member))
}

// An index that fails any call a rebuild makes fails the rebuild, rather
// than leave a member's index short without a word. The rows run in order on
// one worker.
func TestSearchRebuildIndexFails(t *testing.T) {
	// Given a member with two messages, whose index holds a document of no
	// message.
	db, conn, url := clientStack(t)
	member := saveMessages(t, db, conn, 2)
	index := &scriptedIndex{owners: []int64{member}, documents: map[int64][]uuid.UUID{member: newIDs(1)}}
	worker, logs := loggedWorker(t, url, index)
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

	// And the log says why the one that listed no owners gave up; the others
	// name the member instead, whose own run says why.
	require.NoError(t, worker.Shutdown())
	assert.Equal(t, 1, strings.Count(logs.String(), `msg="search rebuild failed" err=`))
	assert.Equal(t, 3, strings.Count(logs.String(), `msg="search rebuild failed" user_ids=`))
	assert.Equal(t, 3, strings.Count(logs.String(), `msg="search member rebuild failed" user_id=`))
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

// A message whose stored text cannot be read fails its run, rather than
// reach the index without its body.
func TestSearchIndexingTextUnreadable(t *testing.T) {
	// Given a message with parts, in a database that cannot list any.
	db, conn, url := clientStack(t)
	member := saveMessages(t, db, conn, 1)
	var account int64
	var message uuid.UUID
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT connected_account_id, id FROM messages").Scan(&account, &message))
	_, err := db.SaveMessageParts(t.Context(), account, message, messagecontent.Part{MediaType: "text/html", Kind: messagecontent.KindText})
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "ALTER TABLE message_parts RENAME COLUMN charset TO gone")
	require.NoError(t, err)
	index := &scriptedIndex{}
	waits := DefaultWaits()
	waits.SearchRetries = quick(waits.SearchRetries)
	worker := launchSearch(t, url, index, waits)

	// When a run indexes it.
	_, err = enqueueIndexing(t, worker, member, []uuid.UUID{message}).GetResult(dbos.WithHandleTimeout(wait))

	// Then the run failed there, and the index got nothing.
	require.ErrorContains(t, err, "read body text")
	assert.Zero(t, index.written())
}

// A rebuild whose runs cannot be saved fails, whether the client cannot save
// the rebuild or the rebuild cannot save a member's run, which it logs.
func TestSearchRebuildNotSaved(t *testing.T) {
	for _, c := range []struct {
		name, workflow, want string
		logged               bool
	}{
		{"the rebuild", searchRebuildWorkflow, "queue the search rebuild", false},
		{"a member's run", searchMemberRebuildWorkflow, "insert rejected", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a database that refuses the run.
			url := postgrestest.Migrated(t)
			conn, err := pgx.Connect(t.Context(), url)
			require.NoError(t, err)
			t.Cleanup(func() { assert.NoError(t, conn.Close(context.Background())) })
			refuseInsert(t, conn, "dbos.workflow_status", "name", c.workflow)
			index := &scriptedIndex{owners: []int64{7}}
			worker, logs := loggedWorker(t, url, index)

			// When a rebuild is asked for.
			_, err = newRebuildClient(t, url).RebuildSearch(t.Context(), wait)
			require.NoError(t, worker.Shutdown())

			// Then it fails with the database's error, not as one still going on.
			require.ErrorContains(t, err, c.want)
			require.ErrorContains(t, err, "insert rejected")
			assert.NotContains(t, err.Error(), "stopped")
			assert.Zero(t, runs(t, conn, c.workflow))
			assert.Zero(t, index.written())
			assert.Equal(t, c.logged, strings.Contains(logs.String(), `msg="search rebuild failed" err=`), logs.String())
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
	s, _ := newServices(t, url, noGmailClient(), &scriptedIndex{})
	_, err = newWorker(url, "worker", s, DefaultWaits(), discard)

	// Then it fails with the database's error.
	require.ErrorContains(t, err, "insert rejected")
}

// A member whose rebuild keeps failing fails the rebuild, naming them, but
// only once the other members' rebuilds have ended: 9 comes after 8 and fails
// too, so the error names both only if the rebuild went on past 8. The log
// names them too.
func TestSearchRebuildFails(t *testing.T) {
	// Given the indexes of three owners, two of which refuse writes.
	url := postgrestest.Migrated(t)
	index := &scriptedIndex{owners: []int64{7, 8, 9}, refuse: map[int64]bool{8: true, 9: true}}
	worker, logs := loggedWorker(t, url, index)

	// When a rebuild runs.
	_, err := newRebuildClient(t, url).RebuildSearch(t.Context(), wait)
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

// A worker that stops while an indexing run and an account's removal write,
// and while a rebuild lists its owners, logs none as failed: all are saved,
// and resume on its next start.
func TestSearchStopped(t *testing.T) {
	// Given a run of each, held by the index.
	gate := make(chan struct{})
	index := &scriptedIndex{hold: map[int64]chan struct{}{7: gate, 8: gate}, listHold: gate}
	worker, logs := loggedWorker(t, postgrestest.Migrated(t), index)
	enqueueIndexing(t, worker, 7, newIDs(1))
	enqueueRemoval(t, worker, 8, 21)
	_, err := dbos.Enqueue[SearchRebuildOutput](worker.Context(), searchRebuildQueue, searchRebuildWorkflow, struct{}{})
	require.NoError(t, err)
	require.Eventually(t, func() bool { return index.written() == 2 && index.ownersListed() == 1 }, wait, 20*time.Millisecond)

	// When the worker stops.
	require.NoError(t, worker.Shutdown())

	// Then the log says none failed.
	assert.NotContains(t, logs.String(), "search indexing failed")
	assert.NotContains(t, logs.String(), "search account removal failed")
	assert.NotContains(t, logs.String(), "search rebuild failed")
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
