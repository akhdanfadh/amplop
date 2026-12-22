package mailjobs

import (
	"context"
	"errors"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/connectedaccount"
)

// accountRemovalWorkflow names the account removal in DBOS's tables, where
// enqueued runs outlive the code that made them. Its runs use
// [googleQueue].
const accountRemovalWorkflow = "amplop.account-removal"

// The account removal's step names, which DBOS records for each run: a
// discard follows a revoke that kept failing. A run an older release left
// unfinished resumes on this one only while they stay the same
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
const (
	revokeTokenStep  = "revoke token"
	discardTokenStep = "discard token"
)

// AccountRemovalInput is the account removal workflow's input: the
// removal a disconnect saved. The step reads the token when it runs, so
// the input holds no secret.
type AccountRemovalInput struct {
	RemovalID int64
}

// registerAccountRemoval registers the workflow that revokes tokens with
// removals.
func registerAccountRemoval(w *dbosutil.Worker, removals *connectedaccount.Service, retries dbosutil.Retries, logger *slog.Logger) {
	run := func(ctx dbos.Context, input AccountRemovalInput) (connectedaccount.RevokeOutcome, error) {
		return runAccountRemoval(ctx, removals, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(accountRemovalWorkflow))
}

// runAccountRemoval revokes input's token, retrying each step as retries
// says, logs the outcome to logger by removal ID, and returns it. When Google
// keeps failing past the retries, it discards the removal, so the sealed
// token is not kept, and returns the removal's error.
func runAccountRemoval(ctx dbos.Context, removals *connectedaccount.Service, input AccountRemovalInput, retries dbosutil.Retries, logger *slog.Logger) (connectedaccount.RevokeOutcome, error) {
	// 1. Revoke. Revoking is repeat-safe: Google takes a token it no
	// longer knows as revoked, and a finished one leaves nothing to do.
	outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (connectedaccount.RevokeOutcome, error) {
		return removals.Revoke(stepCtx, input.RemovalID)
	}, append(retries.Options(), dbos.WithStepName(revokeTokenStep))...)
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return "", ctx.Err()
	}
	if err == nil {
		level := slog.LevelInfo
		if outcome == connectedaccount.RevokeUnreadable {
			level = slog.LevelWarn
		}
		logger.Log(ctx, level, "account removal", "removal_id", input.RemovalID, "outcome", outcome)
		return outcome, nil
	}

	// 2. Give up: revoking is best effort, and the token lapses unused. A
	// missing Google client never gets here: the job is registered only
	// with Gmail.
	logger.WarnContext(ctx, "account removal failed", "removal_id", input.RemovalID, "err", err)
	_, discardErr := dbos.RunAsStep(ctx, func(stepCtx context.Context) (struct{}, error) {
		return struct{}{}, removals.Discard(stepCtx, input.RemovalID)
	}, append(retries.Options(), dbos.WithStepName(discardTokenStep))...)
	return "", errors.Join(err, discardErr)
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
