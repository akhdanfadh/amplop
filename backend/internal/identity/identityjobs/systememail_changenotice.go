package identityjobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/systememail"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/util/memberid"
)

// systemEmailChangeNoticeWorkflow names the change notice in DBOS's tables,
// where enqueued runs outlive the code that made them. Its runs use
// [emailQueue].
const systemEmailChangeNoticeWorkflow = "amplop.system-email-change-notice"

// SystemEmailChangeNoticeInput is the change notice workflow's input: the
// replacement a save kept, who saved, and when. The steps read the settings
// and the addresses, so the input holds no secret and no personal data.
type SystemEmailChangeNoticeInput struct {
	ReplacementID int64
	ActorID       int64
	SavedAt       time.Time
}

// registerSystemEmailChangeNotice registers the workflow that sends change
// notices with service.
func registerSystemEmailChangeNotice(w *dbosutil.Worker, service *systememail.Service, waits Waits, logger *slog.Logger) error {
	run := func(ctx dbos.Context, input SystemEmailChangeNoticeInput) ([]recipientOutcome, error) {
		return runSystemEmailChangeNotice(ctx, service, input, waits, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(systemEmailChangeNoticeWorkflow))
	return w.Listen(emailQueue)
}

// runSystemEmailChangeNotice emails every active administrator about input's
// save, as [emailAdministrators] does, then deletes the replaced settings. It
// returns the outcomes, and the errors of the sends.
func runSystemEmailChangeNotice(ctx dbos.Context, service *systememail.Service, input SystemEmailChangeNoticeInput, waits Waits, logger *slog.Logger) ([]recipientOutcome, error) {
	logger = logger.With("replacement_id", input.ReplacementID)
	replacement := systememail.Replacement{ID: input.ReplacementID, ActorID: memberid.From(input.ActorID), SavedAt: input.SavedAt}

	// 1. Email the administrators.
	outcomes, err := emailAdministrators(ctx, administratorsNotice{
		name: "system email change notice",
		list: service.Administrators,
		send: func(ctx context.Context, recipientID memberid.ID) (systememail.Outcome, error) {
			return service.SendChangeNotice(ctx, replacement, recipientID)
		},
	}, waits, logger)
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at the unfinished step.
		return outcomes, ctx.Err()
	}

	// 2. Delete the replaced settings, also after a send gave up: a kept
	// password would need its key at every start.
	if stopErr := discardReplacement(ctx, service, replacement.ID, waits, logger); stopErr != nil {
		return outcomes, stopErr
	}
	return outcomes, err
}

// discardReplacement deletes the replacement with replacementID, trying again
// after waits.DiscardDelay for as long as that fails. It returns an error only
// when the worker stops or DBOS cannot save the wait.
//
// DESIGN: a run that ended with an error is not resumed, and nothing else
// deletes the replacement, so giving up would keep its password for good.
func discardReplacement(ctx dbos.Context, service *systememail.Service, replacementID int64, waits Waits, logger *slog.Logger) error {
	for {
		_, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (struct{}, error) {
			return dbosutil.Retry(stepCtx, waits.StorageRetries, logger, "replaced system email settings not deleted; trying again later",
				func(tryCtx context.Context) (struct{}, error) {
					return struct{}{}, service.DiscardReplacement(tryCtx, replacementID)
				})
		}, dbos.WithStepName("delete replaced settings"))
		if ctx.Err() != nil {
			// The worker is stopping; the next one resumes at this step.
			return ctx.Err()
		}
		if err == nil {
			return nil
		}

		logger.WarnContext(ctx, "replaced system email settings not deleted", "err", err)
		if _, err := dbos.Sleep(ctx, waits.DiscardDelay); err != nil {
			return err
		}
	}
}

// EnqueueSystemEmailChangeNotice saves, in tx, the change notice workflow for
// the replacement with replacementID, which the user with actorID made at
// savedAt, on the email queue, saved as portable JSON, so it commits or rolls
// back with tx. Cancelling ctx stops its statements. It returns DBOS's error,
// after which tx is aborted and must roll back.
func (c *Client) EnqueueSystemEmailChangeNotice(ctx context.Context, tx pgx.Tx, replacementID int64, actorID memberid.ID, savedAt time.Time) error {
	input := SystemEmailChangeNoticeInput{ReplacementID: replacementID, ActorID: actorID.Int64(), SavedAt: savedAt}
	_, err := dbos.Enqueue[[]recipientOutcome](c.client.DBOS(), emailQueue, systemEmailChangeNoticeWorkflow, input,
		portableInTx(ctx, tx)...)
	return err
}
