package dbos

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/passwordreset"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/outgoingmessage"
)

// Client saves amplop's jobs for a worker to run, in a caller's
// transaction, on the kit's client. It implements identitystore's and
// mailstore's Jobs.
type Client struct {
	client *dbosutil.Client
}

// NewClient returns a [Client] saving through client.
func NewClient(client *dbosutil.Client) *Client {
	return &Client{client: client}
}

// EnqueueRecoveryNotice saves, in tx, the recovery notice workflow for the
// recovery of the user with userID at recoveredAt on the email queue, so it
// commits or rolls back with tx. Cancelling ctx stops its statements. It
// returns DBOS's error, after which tx is aborted and must roll back.
func (c *Client) EnqueueRecoveryNotice(ctx context.Context, tx pgx.Tx, userID int64, recoveredAt time.Time) error {
	input := RecoveryNoticeInput{UserID: userID, RecoveredAt: recoveredAt}
	_, err := dbos.Enqueue[[]recipientOutcome](c.client.DBOS(), emailQueue, recoveryNoticeWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}

// EnqueuePasswordResetLink saves, in tx, the reset link workflow for the
// request with attemptID and the account with userID, 0 for none, on the
// email queue, so it commits or rolls back with tx. Cancelling ctx stops
// its statements. It returns DBOS's error, after which tx is aborted and
// must roll back.
func (c *Client) EnqueuePasswordResetLink(ctx context.Context, tx pgx.Tx, attemptID, userID int64) error {
	input := PasswordResetLinkInput{AttemptID: attemptID, UserID: userID}
	_, err := dbos.Enqueue[passwordreset.Outcome](c.client.DBOS(), emailQueue, passwordResetLinkWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}

// EnqueuePasswordChangedNotice saves, in tx, the password changed notice
// workflow for the user with userID and the change at changedAt on the
// email queue, so it commits or rolls back with tx. Cancelling ctx stops
// its statements. It returns DBOS's error, after which tx is aborted and
// must roll back.
func (c *Client) EnqueuePasswordChangedNotice(ctx context.Context, tx pgx.Tx, userID int64, changedAt time.Time) error {
	input := PasswordChangedNoticeInput{UserID: userID, ChangedAt: changedAt}
	_, err := dbos.Enqueue[passwordreset.Outcome](c.client.DBOS(), emailQueue, passwordChangedNoticeWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}

// EnqueueAccountRemoval saves, in tx, the account removal workflow for the
// removal with removalID on the Google queue, so it commits or rolls
// back with tx. Cancelling ctx stops its statements. It returns DBOS's
// error, after which tx is aborted and must roll back.
func (c *Client) EnqueueAccountRemoval(ctx context.Context, tx pgx.Tx, removalID int64) error {
	input := AccountRemovalInput{RemovalID: removalID}
	_, err := dbos.Enqueue[connectedaccount.RevokeOutcome](c.client.DBOS(), googleQueue, accountRemovalWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}

// EnqueueOutgoingMessage saves, in tx, the send workflow for the outgoing
// message with messageID on the Google send queue, so it commits or rolls
// back with tx. The workflow's ID is the message's, so the message has one
// send. Cancelling ctx stops its statements. It returns DBOS's error, after
// which tx is aborted and must roll back.
func (c *Client) EnqueueOutgoingMessage(ctx context.Context, tx pgx.Tx, messageID uuid.UUID) error {
	input := OutgoingMessageInput{MessageID: messageID}
	_, err := dbos.Enqueue[outgoingmessage.Status](c.client.DBOS(), googleSendQueue, outgoingMessageWorkflow, input,
		append(dbosutil.InTx(ctx, tx), dbos.WithEnqueueWorkflowID(outgoingMessageWorkflowID(messageID)))...)
	return err
}

// EnqueueContentDeletion saves, in tx, the content deletion workflow for
// the blobs with blobIDs of the account with accountID on the content
// queue, so it commits or rolls back with tx. Cancelling ctx stops its
// statements. It returns DBOS's error, after which tx is aborted and must
// roll back.
func (c *Client) EnqueueContentDeletion(ctx context.Context, tx pgx.Tx, accountID int64, blobIDs []uuid.UUID) error {
	input := ContentDeletionInput{AccountID: accountID, BlobIDs: blobIDs}
	_, err := dbos.Enqueue[int](c.client.DBOS(), contentQueue, contentDeletionWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}

// EnqueueSearchIndexing saves, in tx, the search indexing workflow for
// member owner's messages with ids on the search queue, in owner's
// partition, so it commits or rolls back with tx. Cancelling ctx stops its
// statements. It returns DBOS's error, after which tx is aborted and must
// roll back.
func (c *Client) EnqueueSearchIndexing(ctx context.Context, tx pgx.Tx, owner int64, ids []uuid.UUID) error {
	input := SearchIndexingInput{OwnerUserID: owner, MessageIDs: ids}
	_, err := dbos.Enqueue[int](c.client.DBOS(), searchQueue, searchIndexingWorkflow, input,
		append(dbosutil.InTx(ctx, tx), dbos.WithEnqueueQueuePartitionKey(searchPartition(owner)))...)
	return err
}

// EnqueueSearchAccountRemoval saves, in tx, the search account removal
// workflow for member owner's account accountID on the search queue, in
// owner's partition, so it commits or rolls back with tx. Cancelling ctx
// stops its statements. It returns DBOS's error, after which tx is aborted
// and must roll back.
func (c *Client) EnqueueSearchAccountRemoval(ctx context.Context, tx pgx.Tx, owner, accountID int64) error {
	input := SearchAccountRemovalInput{OwnerUserID: owner, AccountID: accountID}
	_, err := dbos.Enqueue[struct{}](c.client.DBOS(), searchQueue, searchAccountRemovalWorkflow, input,
		append(dbosutil.InTx(ctx, tx), dbos.WithEnqueueQueuePartitionKey(searchPartition(owner)))...)
	return err
}

// EnqueueAccountContentDeletion saves, in tx, the workflow that deletes
// all content of the disconnected account with accountID on the content
// queue, so it commits or rolls back with tx. Cancelling ctx stops its
// statements. It returns DBOS's error, after which tx is aborted and must
// roll back.
func (c *Client) EnqueueAccountContentDeletion(ctx context.Context, tx pgx.Tx, accountID int64) error {
	input := AccountContentDeletionInput{AccountID: accountID}
	_, err := dbos.Enqueue[struct{}](c.client.DBOS(), contentQueue, accountContentDeletionWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}

// EnqueueSync saves, in a savepoint of tx, the sync workflow for the
// connected account with accountID on the Google queue, so it commits or
// rolls back with tx. Cancelling ctx stops its statements. It reports
// false, saving nothing and leaving tx usable, when the account's sync is
// already queued or running. It returns DBOS's other errors, after which
// tx is aborted and must roll back.
//
// DESIGN: DBOS refuses its return-existing policy inside a caller's
// transaction, and a duplicate fails the insert, which aborts the
// transaction it ran in; the savepoint confines that to the enqueue.
func (c *Client) EnqueueSync(ctx context.Context, tx pgx.Tx, accountID int64) (bool, error) {
	// 1. Open the savepoint before DBOS's insert, which a duplicate fails.
	savepoint, err := tx.Begin(ctx)
	if err != nil {
		return false, err
	}

	// 2. Enqueue in it.
	input := SyncInput{AccountID: accountID}
	_, err = dbos.Enqueue[SyncOutput](c.client.DBOS(), googleQueue, syncWorkflow, input,
		append(dbosutil.InTx(ctx, savepoint), dbos.WithEnqueueDeduplicationID(syncDeduplication(accountID)))...)

	// 3. Undo only the savepoint on a duplicate, which leaves tx usable.
	if errors.Is(err, dbos.ErrQueueDeduplicated) {
		return false, savepoint.Rollback(ctx)
	}
	if err != nil {
		return false, err
	}
	return true, savepoint.Commit(ctx)
}

// SyncScheduleSucceeded reports whether a run of the minute's sync
// schedule succeeded that was created in the window of length within
// ending now. It stops when ctx ends, and returns DBOS's error, joined with
// ctx's when ctx ended first.
func (c *Client) SyncScheduleSucceeded(ctx context.Context, within time.Duration) (bool, error) {
	// The read takes a copy of DBOS's context that ctx's end cancels: a
	// stalled read must not outlive the request.
	scoped, release, err := c.client.Scoped(ctx, scheduleReadTimeout)
	if err != nil {
		return false, err
	}
	defer release()

	// DBOS dates its runs by PostgreSQL's clock, a real one, so the window
	// counts by real time too, not by the clock amplop's services are
	// given.
	runs, err := dbos.ListWorkflows(scoped,
		dbos.WithFilterScheduleName(syncSchedule),
		dbos.WithFilterStatus(dbos.WorkflowStatusSuccess),
		dbos.WithFilterCreatedAfter(time.Now().Add(-within)),
		dbos.WithFilterLimit(1),
		dbos.WithFilterLoadInput(false),
		dbos.WithFilterLoadOutput(false),
	)
	// The cancel above makes DBOS report a cancellation, so ctx's own
	// error goes with it: a request past its deadline then answers 503.
	if err != nil && ctx.Err() != nil {
		return false, errors.Join(ctx.Err(), err)
	}
	if err != nil {
		return false, err
	}
	return len(runs) > 0, nil
}

// RebuildSearch asks the worker to rebuild every member's search index, on
// the queue searchRebuildQueue, and waits until the rebuild ends, for at
// most timeout and until ctx ends. It returns what the rebuild did, or its
// error, which names the members whose rebuild failed. When it stops
// waiting first, the rebuild goes on in the worker, and it returns an
// error saying so; when it stops while still queueing it, the rebuild runs
// only if the queueing had been saved.
func (c *Client) RebuildSearch(ctx context.Context, timeout time.Duration) (SearchRebuildOutput, error) {
	// Every step runs with a copy of DBOS's context that timeout and ctx's
	// end cancel, as in SyncScheduleSucceeded.
	scoped, release, err := c.client.Scoped(ctx, timeout)
	if err != nil {
		return SearchRebuildOutput{}, err
	}
	defer release()

	// 1. Queue the rebuild in a transaction of the client's own, which
	// scoped's end stops even while a lock elsewhere holds the insert.
	handle, err := c.enqueueRebuild(scoped)
	if err != nil && scoped.Err() != nil {
		return SearchRebuildOutput{}, fmt.Errorf("stopped queueing the search rebuild, which runs only if it was saved: %w", err)
	}
	if err != nil {
		return SearchRebuildOutput{}, err
	}

	// 2. Wait for it.
	output, err := handle.GetResult()
	if err != nil && scoped.Err() != nil {
		return SearchRebuildOutput{}, fmt.Errorf("stopped waiting for search rebuild %s, which goes on in the worker: %w", handle.GetWorkflowID(), err)
	}
	return output, err
}

// enqueueRebuild saves a rebuild of every member on searchRebuildQueue, in
// a transaction on a connection of its own, all with ctx, and returns its
// handle, which waits with ctx. It returns the connection's, the
// transaction's, or DBOS's error, after which nothing is saved unless the
// commit itself was cut short.
func (c *Client) enqueueRebuild(ctx dbos.Context) (dbos.WorkflowHandle[SearchRebuildOutput], error) {
	var handle dbos.WorkflowHandle[SearchRebuildOutput]
	err := c.client.Tx(ctx, func(tx pgx.Tx) error {
		var err error
		handle, err = dbos.Enqueue[SearchRebuildOutput](ctx, searchRebuildQueue, searchRebuildWorkflow, struct{}{},
			dbosutil.InTx(ctx, tx)...)
		return err
	})
	if err != nil {
		return nil, fmt.Errorf("queue the search rebuild: %w", err)
	}
	return handle, nil
}

// scheduleReadTimeout bounds [Client.SyncScheduleSucceeded] when its
// caller sets no shorter deadline, amplop's choice: under a request's
// 10-second work limit.
const scheduleReadTimeout = 5 * time.Second
