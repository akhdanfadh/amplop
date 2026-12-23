package identityjobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/passwordreset"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/util/memberid"
)

// passwordChangedNoticeWorkflow names the password changed notice in DBOS's
// tables, where enqueued runs outlive the code that made them. Its runs use
// [emailQueue].
const passwordChangedNoticeWorkflow = "amplop.password-changed-notice"

// sendChangedNoticeStep names the password changed notice's one step in
// DBOS's tables.
const sendChangedNoticeStep = "send notice"

// PasswordChangedNoticeInput is the password changed notice workflow's
// input: the user whose password a reset link changed, and when. The step
// reads the address when it runs, so the input holds no personal data.
type PasswordChangedNoticeInput struct {
	UserID    int64
	ChangedAt time.Time
}

// registerPasswordChangedNotice registers the workflow that sends password
// changed notices with service, or nothing when service is nil.
func registerPasswordChangedNotice(w *dbosutil.Worker, service *passwordreset.Service, retries dbosutil.Retries, logger *slog.Logger) error {
	if service == nil {
		return nil
	}
	run := func(ctx dbos.Context, input PasswordChangedNoticeInput) (passwordreset.Outcome, error) {
		return runPasswordChangedNotice(ctx, service, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(passwordChangedNoticeWorkflow))
	return w.Listen(emailQueue)
}

// runPasswordChangedNotice sends the notice of input's change, retrying as
// retries says, and logs to logger, by user ID and adding no address itself,
// each failed try that another follows and the outcome. It returns the
// outcome, or the last try's error once the tries are used up.
func runPasswordChangedNotice(ctx dbos.Context, service *passwordreset.Service, input PasswordChangedNoticeInput, retries dbosutil.Retries, logger *slog.Logger) (passwordreset.Outcome, error) {
	logger = logger.With("user_id", input.UserID)
	// One step makes every try, and DBOS retries nothing. A send is not
	// repeat-safe: one that succeeded just before a crash runs again, as does
	// an unconfirmed one, which is retried on purpose; a second copy of this
	// notice costs less than none.
	outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (passwordreset.Outcome, error) {
		return dbosutil.Retry(stepCtx, retries, logger, "password changed notice not sent; trying again later",
			func(ctx context.Context) (passwordreset.Outcome, error) {
				return service.SendNotice(ctx, memberid.From(input.UserID), input.ChangedAt)
			})
	}, dbos.WithStepName(sendChangedNoticeStep))
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return "", ctx.Err()
	}
	if err != nil {
		logger.WarnContext(ctx, "password changed notice failed", "err", err)
		return "", err
	}
	level := slog.LevelInfo
	if outcome.Failed() {
		level = slog.LevelWarn
	}
	logger.Log(ctx, level, "password changed notice", "outcome", outcome)
	return outcome, nil
}

// EnqueuePasswordChangedNotice saves, in tx, the password changed notice
// workflow for the user with userID and the change at changedAt on the
// email queue, saved as portable JSON, so it commits or rolls back with tx.
// Cancelling ctx stops its statements. It returns DBOS's error, after which
// tx is aborted and must roll back.
func (c *Client) EnqueuePasswordChangedNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID, changedAt time.Time) error {
	input := PasswordChangedNoticeInput{UserID: userID.Int64(), ChangedAt: changedAt}
	_, err := dbos.Enqueue[passwordreset.Outcome](c.client.DBOS(), emailQueue, passwordChangedNoticeWorkflow, input,
		portableInTx(ctx, tx)...)
	return err
}
