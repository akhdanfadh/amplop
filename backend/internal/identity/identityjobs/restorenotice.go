package identityjobs

import (
	"context"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/restorenotice"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/util/memberid"
)

// restoreNoticeWorkflow names the email about a restore in DBOS's tables,
// where enqueued runs outlive the code that made them. Its runs use
// [emailQueue].
const restoreNoticeWorkflow = "amplop.restore-notice"

// RestoreNoticeInput is the restore notice workflow's input: the member it
// goes to. The step reads the address and the restore's times when it runs,
// so the input holds no personal data.
type RestoreNoticeInput struct {
	UserID int64
}

// registerRestoreNotice registers the workflow that emails a member about a
// restore with service.
//
// DESIGN: a run for each member, and not one that goes through them all, so
// a member whose mail server refuses for now holds nobody up.
func registerRestoreNotice(w *dbosutil.Worker, service *restorenotice.Service, waits Waits, logger *slog.Logger) error {
	run := func(ctx dbos.Context, input RestoreNoticeInput) (restorenotice.Outcome, error) {
		return runRestoreNotice(ctx, service, input, waits, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(restoreNoticeWorkflow))
	return w.Listen(emailQueue)
}

// runRestoreNotice sends the email of input, retrying as waits says, records
// one that did not go, and logs to logger, by user ID and adding no address
// itself, each failed try that another follows and the outcome. It returns the
// outcome, or the last try's error once the tries are used up.
func runRestoreNotice(ctx dbos.Context, service *restorenotice.Service, input RestoreNoticeInput, waits Waits, logger *slog.Logger) (restorenotice.Outcome, error) {
	logger = logger.With("user_id", input.UserID)
	// A send that succeeded just before a crash runs again, as does an
	// unconfirmed one: a second copy of this email costs less than none.
	outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (restorenotice.Outcome, error) {
		return dbosutil.Retry(stepCtx, waits.NoticeRetries, logger, "restore notice not sent; trying again later",
			func(tryCtx context.Context) (restorenotice.Outcome, error) {
				return service.SendEmail(tryCtx, memberid.From(input.UserID))
			})
	}, dbos.WithStepName("send notice"))
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return "", ctx.Err()
	}

	// 1. Log the outcome before the give up, which can go round for long.
	switch {
	case err != nil:
		logger.WarnContext(ctx, "restore notice failed", "err", err)
	case outcome.Failed():
		logger.WarnContext(ctx, "restore notice", "outcome", outcome)
	default:
		logger.InfoContext(ctx, "restore notice", "outcome", outcome)
	}

	// 2. Record an email that did not go.
	if err != nil || outcome != restorenotice.Outcome(systememail.OutcomeSent) {
		if err := giveUpRestoreNotice(ctx, service, input, waits, logger); err != nil {
			return "", err
		}
	}
	return outcome, err
}

// giveUpRestoreNotice records that the email of input did not go, trying again
// after waits.GiveUpDelay for as long as that fails. It returns an error only
// when the worker stops or DBOS cannot save the wait.
//
// DESIGN: a run that ended with an error is not resumed, so returning one here
// would leave the email on its way for good, and nobody could have it sent
// again.
func giveUpRestoreNotice(ctx dbos.Context, service *restorenotice.Service, input RestoreNoticeInput, waits Waits, logger *slog.Logger) error {
	for {
		_, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (struct{}, error) {
			return dbosutil.Retry(stepCtx, waits.StorageRetries, logger, "unsent restore notice not recorded; trying again later",
				func(tryCtx context.Context) (struct{}, error) {
					return struct{}{}, service.GiveUp(tryCtx, memberid.From(input.UserID))
				})
		}, dbos.WithStepName("give up"))
		if ctx.Err() != nil {
			// The worker is stopping; the next one resumes at this step.
			return ctx.Err()
		}
		if err == nil {
			return nil
		}

		logger.WarnContext(ctx, "unsent restore notice not recorded", "err", err)
		if _, err := dbos.Sleep(ctx, waits.GiveUpDelay); err != nil {
			return err
		}
	}
}

// EnqueueRestoreNotice saves, in tx, the restore notice workflow for the user
// with userID on the email queue, as portable JSON, so it commits or rolls
// back with tx. It returns DBOS's error, after which tx must roll back.
func (c *Client) EnqueueRestoreNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID) error {
	input := RestoreNoticeInput{UserID: userID.Int64()}
	_, err := dbos.Enqueue[restorenotice.Outcome](c.client.DBOS(), emailQueue, restoreNoticeWorkflow, input,
		portableInTx(ctx, tx)...)
	return err
}
