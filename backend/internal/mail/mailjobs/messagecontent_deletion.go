package mailjobs

import (
	"context"
	"log/slog"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/messagecontent"
)

// The content deletions' names in DBOS's tables, where enqueued runs
// outlive the code that made them. Their runs use [contentQueue].
const (
	contentDeletionWorkflow        = "amplop.content-deletion"
	accountContentDeletionWorkflow = "amplop.account-content-deletion"
)

// The content deletions' step names, which DBOS records for each run. A run
// an older release left unfinished resumes on this one only while they stay
// the same (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
const (
	deleteContentStep        = "delete content"
	deleteAccountContentStep = "delete account content"
)

// ContentDeletionInput is the content deletion workflow's input: the
// blobs of messages a transaction deleted, by ID, which names no mail.
type ContentDeletionInput struct {
	AccountID int64
	BlobIDs   []uuid.UUID
}

// AccountContentDeletionInput is the account content deletion workflow's
// input: the disconnected account whose content goes.
type AccountContentDeletionInput struct {
	AccountID int64
}

// contentStore deletes stored message content, e.g. s3.Store.
type contentStore interface {
	Delete(ctx context.Context, refs []messagecontent.Ref) error
	DeleteAccount(ctx context.Context, account int64) error
}

// registerContentDeletion registers the workflow that deletes content
// from store, or nothing when store is nil.
func registerContentDeletion(w *dbosutil.Worker, store contentStore, retries dbosutil.Retries, logger *slog.Logger) error {
	if store == nil {
		return nil
	}
	run := func(ctx dbos.Context, input ContentDeletionInput) (int, error) {
		return runContentDeletion(ctx, store, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(contentDeletionWorkflow))
	return w.Listen(contentQueue)
}

// runContentDeletion deletes input's content from store, retrying as retries
// says, and returns how many it deleted. When the store keeps failing past
// the retries, it logs to logger and returns the store's error.
//
// DESIGN: Content no part names is also what the scheduled cleanup's daily
// sweep deletes ([messagecontent.Service.DeleteUnusedContent]), so a run
// that gives up leaves the content only until then.
func runContentDeletion(ctx dbos.Context, store contentStore, input ContentDeletionInput, retries dbosutil.Retries, logger *slog.Logger) (int, error) {
	refs := make([]messagecontent.Ref, len(input.BlobIDs))
	for i, id := range input.BlobIDs {
		refs[i] = messagecontent.Ref{Account: input.AccountID, ID: id}
	}
	// Deleting is repeat-safe: content already gone is no error.
	_, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (struct{}, error) {
		return struct{}{}, store.Delete(stepCtx, refs)
	}, append(retries.Options(), dbos.WithStepName(deleteContentStep))...)
	if err != nil {
		if ctx.Err() == nil {
			logger.WarnContext(ctx, "content deletion failed", "account_id", input.AccountID, "err", err)
		}
		return 0, err
	}
	return len(refs), nil
}

// registerAccountContentDeletion registers the workflow that deletes a
// disconnected account's content from store, or nothing when store is nil.
//
// DESIGN: A job of its own, not a step of the account removal, so a store
// that fails or stalls never holds the token's revocation, and a worker
// without Google settings still deletes the content.
func registerAccountContentDeletion(w *dbosutil.Worker, store contentStore, retries dbosutil.Retries, logger *slog.Logger) error {
	if store == nil {
		return nil
	}
	run := func(ctx dbos.Context, input AccountContentDeletionInput) (struct{}, error) {
		return struct{}{}, runAccountContentDeletion(ctx, store, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(accountContentDeletionWorkflow))
	return w.Listen(contentQueue)
}

// runAccountContentDeletion deletes all of input's account's content from
// store, retrying as retries says. When the store keeps failing past the
// retries, it logs to logger and returns the store's error; the sweep deletes
// the content later, as no part names it any more.
func runAccountContentDeletion(ctx dbos.Context, store contentStore, input AccountContentDeletionInput, retries dbosutil.Retries, logger *slog.Logger) error {
	// Deleting is repeat-safe: an empty prefix deletes nothing.
	_, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (struct{}, error) {
		return struct{}{}, store.DeleteAccount(stepCtx, input.AccountID)
	}, append(retries.Options(), dbos.WithStepName(deleteAccountContentStep))...)
	if err != nil && ctx.Err() == nil {
		logger.WarnContext(ctx, "account content deletion failed", "account_id", input.AccountID, "err", err)
	}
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
