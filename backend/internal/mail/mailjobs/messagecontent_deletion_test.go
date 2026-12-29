package mailjobs

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/folder"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// syncedFolder is where, in a content folder, amplop keeps what it synced
// (messagecontent/folder's package comment).
const syncedFolder = "amplop-content/synced"

// contentFolder is a store on a folder of its own that counts the deletions
// asked of it, each once it has ended.
type contentFolder struct {
	*folder.Store
	dir   string
	calls atomic.Int32
}

func (f *contentFolder) Delete(ctx context.Context, refs []messagecontent.Ref) error {
	defer f.calls.Add(1)
	return f.Store.Delete(ctx, refs)
}

func (f *contentFolder) DeleteAccount(ctx context.Context, account int64) error {
	defer f.calls.Add(1)
	return f.Store.DeleteAccount(ctx, account)
}

// newContentFolder returns a store that holds content for each of refs.
func newContentFolder(t *testing.T, refs ...messagecontent.Ref) *contentFolder {
	t.Helper()
	dir := t.TempDir()
	store, err := folder.Open(t.Context(), dir, microtime.Now, discard)
	require.NoError(t, err)
	for _, ref := range refs {
		require.NoError(t, store.Put(t.Context(), ref, strings.NewReader("content")))
	}
	return &contentFolder{Store: store, dir: dir}
}

// held returns what the store holds.
func (f *contentFolder) held(t *testing.T) []messagecontent.Ref {
	t.Helper()
	var refs []messagecontent.Ref
	for ref, err := range f.ListOlder(t.Context(), microtime.Now().Add(time.Hour)) {
		require.NoError(t, err)
		refs = append(refs, ref)
	}
	return refs
}

// refuse takes amplop's right to change the folder away until the test
// ends, as a disk that fails does.
func (f *contentFolder) refuse(t *testing.T) {
	t.Helper()
	stored := filepath.Join(f.dir, syncedFolder)
	require.NoError(t, os.Chmod(stored, 0))
	t.Cleanup(func() { assert.NoError(t, os.Chmod(stored, 0o700)) })
}

// contentWorker launches a worker on url deleting content from store,
// retrying as jobs says, without Google settings.
func contentWorker(t *testing.T, url string, store contentStore, jobs Waits) *dbosutil.Worker {
	t.Helper()
	s, _ := newServices(t, url, noGmailClient(), &scriptedIndex{})
	s.content = store
	return launchWorker(t, url, s, jobs)
}

// The content a job names is deleted, and no other content of the account.
func TestContentDeletion(t *testing.T) {
	// Given an account's content, one of it not named by the job.
	gone := []uuid.UUID{uuid.New(), uuid.New()}
	kept := messagecontent.Ref{Account: 7, ID: uuid.New()}
	store := newContentFolder(t, messagecontent.Ref{Account: 7, ID: gone[0]}, messagecontent.Ref{Account: 7, ID: gone[1]}, kept)
	worker := contentWorker(t, postgrestest.Migrated(t), store, DefaultWaits())

	// When the job runs.
	handle, err := dbos.Enqueue[int](worker.Context(), contentQueue, contentDeletionWorkflow, ContentDeletionInput{AccountID: 7, BlobIDs: gone})
	require.NoError(t, err)
	deleted, err := handle.GetResult(dbos.WithHandleTimeout(wait))

	// Then only the other content is left.
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)
	assert.Equal(t, []messagecontent.Ref{kept}, store.held(t))
}

// A disconnected account's content is all deleted, and no other account's.
func TestAccountContentDeletion(t *testing.T) {
	// Given the content of two accounts.
	kept := messagecontent.Ref{Account: 90, ID: uuid.New()}
	store := newContentFolder(t, messagecontent.Ref{Account: 9, ID: uuid.New()}, messagecontent.Ref{Account: 9, ID: uuid.New()}, kept)
	worker := contentWorker(t, postgrestest.Migrated(t), store, DefaultWaits())

	// When the job for one of them runs.
	handle, err := dbos.Enqueue[struct{}](worker.Context(), contentQueue, accountContentDeletionWorkflow, AccountContentDeletionInput{AccountID: 9})
	require.NoError(t, err)
	_, err = handle.GetResult(dbos.WithHandleTimeout(wait))

	// Then only the other's is left.
	require.NoError(t, err)
	assert.Equal(t, []messagecontent.Ref{kept}, store.held(t))
}

// A store that keeps failing is retried with its policy, and the run
// fails, leaving the content for the sweep.
func TestContentDeletionGivesUp(t *testing.T) {
	waits := DefaultWaits()
	waits.ContentRetries = quick(waits.ContentRetries)
	ref := messagecontent.Ref{Account: 7, ID: uuid.New()}
	for name, enqueue := range map[string]func(ctx dbos.Context) (string, error){
		"messages' content": func(ctx dbos.Context) (string, error) {
			handle, err := dbos.Enqueue[int](ctx, contentQueue, contentDeletionWorkflow, ContentDeletionInput{AccountID: ref.Account, BlobIDs: []uuid.UUID{ref.ID}})
			if err != nil {
				return "", err
			}
			return handle.GetWorkflowID(), nil
		},
		"an account's content": func(ctx dbos.Context) (string, error) {
			handle, err := dbos.Enqueue[struct{}](ctx, contentQueue, accountContentDeletionWorkflow, AccountContentDeletionInput{AccountID: ref.Account})
			if err != nil {
				return "", err
			}
			return handle.GetWorkflowID(), nil
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a store that refuses to delete.
			store := newContentFolder(t, ref)
			store.refuse(t)
			worker := contentWorker(t, postgrestest.Migrated(t), store, waits)

			// When the job runs.
			id, err := enqueue(worker.Context())
			require.NoError(t, err)
			handle, err := dbos.RetrieveWorkflow[any](worker.Context(), id)
			require.NoError(t, err)
			_, err = handle.GetResult(dbos.WithHandleTimeout(wait))

			// Then it fails with the store's error after its retries.
			require.ErrorContains(t, err, "permission denied")
			assert.Equal(t, int32(6), store.calls.Load(), "the first attempt and 5 retries")
		})
	}
}

// A disconnect saves the deletion of the account's content beside its
// removal, which a worker without Google settings runs.
func TestClientAccountContent(t *testing.T) {
	// Given an account with stored content, disconnected.
	s := newContentStack(t)
	kept := messagecontent.Ref{Account: s.account + 1, ID: uuid.New()}
	store := newContentFolder(t, append(s.refs(), kept)...)
	var member int64
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT user_id FROM connected_accounts WHERE id = $1", s.account).Scan(&member))
	_, err := s.db.DeleteConnectedAccount(t.Context(), memberid.From(member), s.account, keepCredential)
	require.NoError(t, err)

	// When a worker runs.
	contentWorker(t, s.url, store, DefaultWaits())

	// Then the account's content goes, and no other account's.
	require.Eventually(t, func() bool { return store.calls.Load() == 1 }, wait, 50*time.Millisecond)
	assert.Equal(t, []messagecontent.Ref{kept}, store.held(t))
}

// contentStack is a [clientStack] with a connected account holding one
// synchronized message whose parts name stored blobs.
type contentStack struct {
	db      *mailstore.DB
	conn    *pgx.Conn
	url     string
	update  func(context.Context, mailsync.Change) error
	account int64
	blobs   []uuid.UUID
}

// refs returns the refs of the account's stored blobs.
func (s contentStack) refs() []messagecontent.Ref {
	refs := make([]messagecontent.Ref, len(s.blobs))
	for i, blob := range s.blobs {
		refs[i] = messagecontent.Ref{Account: s.account, ID: blob}
	}
	return refs
}

func newContentStack(t *testing.T) contentStack {
	t.Helper()
	db, conn, url := clientStack(t)
	var member int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&member))
	ring, err := encryption.New("AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	account, err := connectAccount(t, db, ring, member,
		connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}, "refresh-secret-1")
	require.NoError(t, err)

	update := func(ctx context.Context, change mailsync.Change) error {
		_, err := db.UpdateSyncedMail(ctx, account.ID, func(mailsync.SyncState) (mailsync.Change, error) {
			return change, nil
		})
		return err
	}
	running := mailsync.SyncState{Status: mailsync.StatusRunning, Position: "1", Generation: 1}
	require.NoError(t, update(t.Context(), mailsync.Change{State: running, Mailboxes: []mailsync.Mailbox{}, Saved: []mailsync.Message{{
		ProviderID: "m1", ThreadID: "t1", InternalDate: time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC), Version: 1,
	}}}))
	var message uuid.UUID
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM messages WHERE connected_account_id = $1", account.ID).Scan(&message))
	blobs := []uuid.UUID{uuid.New(), uuid.New()}
	_, err = db.SaveMessageParts(t.Context(), account.ID, message, messagecontent.Part{
		MediaType: "multipart/alternative", Kind: messagecontent.KindMultipart, Parts: []messagecontent.Part{
			{ID: "0", MediaType: "text/plain", Kind: messagecontent.KindText, BlobID: blobs[0]},
			{ID: "1", MediaType: "text/html", Kind: messagecontent.KindText, BlobID: blobs[1]},
		},
	})
	require.NoError(t, err)
	return contentStack{db: db, conn: conn, url: url, update: update, account: account.ID, blobs: blobs}
}

// contentDeletions returns the statuses of the content deletion runs.
func contentDeletions(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(t.Context(), "SELECT status FROM dbos.workflow_status WHERE name = $1", contentDeletionWorkflow)
	require.NoError(t, err)
	statuses, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return statuses
}

// Synchronization deleting a message, by name or in a full sync's sweep,
// saves the deletion of its content, which a worker runs, and of no kept
// message's.
func TestClientContentDeletion(t *testing.T) {
	// The second generation, which saved the kept message.
	running := mailsync.SyncState{Status: mailsync.StatusRunning, Position: "1", Generation: 2}
	tests := map[string]mailsync.Change{
		"by name":  {State: running, Deleted: []string{"m1"}},
		"by sweep": {State: running, DeleteEarlier: 10},
	}
	for name, change := range tests {
		t.Run(name, func(t *testing.T) {
			// Given an account with two messages, each with stored content.
			s := newContentStack(t)
			require.NoError(t, s.update(t.Context(), mailsync.Change{State: running, Saved: []mailsync.Message{{
				ProviderID: "kept", ThreadID: "t-kept", InternalDate: time.Date(2026, 11, 2, 9, 30, 0, 0, time.UTC), Version: 1,
			}}}))
			var kept uuid.UUID
			require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT id FROM messages WHERE provider_message_id = 'kept'").Scan(&kept))
			keptRef := messagecontent.Ref{Account: s.account, ID: uuid.New()}
			_, err := s.db.SaveMessageParts(t.Context(), s.account, kept, messagecontent.Part{
				ID: "0", MediaType: "text/plain", Kind: messagecontent.KindText, BlobID: keptRef.ID,
			})
			require.NoError(t, err)
			store := newContentFolder(t, append(s.refs(), keptRef)...)

			// When synchronization deletes the first, and a worker runs the
			// job this write saved.
			require.NoError(t, s.update(t.Context(), change))
			queued := contentDeletions(t, s.conn)
			contentWorker(t, s.url, store, DefaultWaits())
			require.Eventually(t, func() bool { return slices.Equal(contentDeletions(t, s.conn), []string{"SUCCESS"}) }, wait, 50*time.Millisecond)

			// Then the job waited for the worker, which deleted the first
			// message's content alone.
			assert.Equal(t, []string{"ENQUEUED"}, queued)
			assert.Equal(t, []messagecontent.Ref{keptRef}, store.held(t))
		})
	}
}

// A delete that fails as it commits rolls its content deletion back with
// it, and keeps the message.
func TestClientContentRollback(t *testing.T) {
	s := newContentStack(t)
	indexing := runs(t, s.conn, searchIndexingWorkflow)
	_, err := s.conn.Exec(t.Context(), `CREATE FUNCTION reject_delete() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'delete rejected'; END $$`)
	require.NoError(t, err)
	_, err = s.conn.Exec(t.Context(), "CREATE CONSTRAINT TRIGGER reject_delete AFTER DELETE ON messages DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_delete()")
	require.NoError(t, err)

	err = s.update(t.Context(), mailsync.Change{
		State:   mailsync.SyncState{Status: mailsync.StatusRunning, Position: "1", Generation: 1},
		Deleted: []string{"m1"},
	})

	require.ErrorContains(t, err, "delete rejected")
	assert.Empty(t, contentDeletions(t, s.conn))
	assert.Equal(t, indexing, runs(t, s.conn, searchIndexingWorkflow), "no search run for the delete")
	var messages int
	require.NoError(t, s.conn.QueryRow(t.Context(), "SELECT count(*) FROM messages").Scan(&messages))
	assert.Equal(t, 1, messages)
}
