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

// passwordResetLinkWorkflow names the reset link job in DBOS's tables, where
// enqueued runs outlive the code that made them. Its runs use [emailQueue].
const passwordResetLinkWorkflow = "amplop.password-reset-link"

// sendResetLinkStep names the reset link job's one step in DBOS's tables.
const sendResetLinkStep = "send link"

// PasswordResetLinkInput is the reset link workflow's input: the request's
// attempt and the ID of the account with the requested email, 0 for none.
// The request looked the ID up, so the input holds no email, and the step
// reads the address when it runs.
type PasswordResetLinkInput struct {
	AttemptID int64
	UserID    int64
}

// registerPasswordResetLink registers the workflow that sends reset links
// with service.
func registerPasswordResetLink(w *dbosutil.Worker, service *passwordreset.Service, retries dbosutil.Retries, logger *slog.Logger) error {
	run := func(ctx dbos.Context, input PasswordResetLinkInput) (passwordreset.Outcome, error) {
		return runPasswordResetLink(ctx, service, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(passwordResetLinkWorkflow))
	return w.Listen(emailQueue)
}

// runPasswordResetLink sends the link input's request asked for, if its
// account may reset, retrying as retries says, and logs to logger, by attempt
// and user ID and adding no address itself, each failed try that another
// follows and the outcome, with the wait of an account over its limits. It
// returns the outcome, or the last try's error once the tries are used up.
func runPasswordResetLink(ctx dbos.Context, service *passwordreset.Service, input PasswordResetLinkInput, retries dbosutil.Retries, logger *slog.Logger) (passwordreset.Outcome, error) {
	logger = logger.With("attempt_id", input.AttemptID, "user_id", input.UserID)
	// One step makes every try, and DBOS retries nothing:
	// [passwordreset.Service.LinkTry] keeps the link from one try to the
	// next. The step is not repeat-safe across a worker stop: the next worker
	// saves and mails a new link; a second working link costs less than none.
	//
	// The step's saved result is the outcome alone, as runs an older build
	// left hold it, so a run that resumes after its step logs no wait.
	var wait time.Duration
	outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (passwordreset.Outcome, error) {
		try := service.LinkTry(input.AttemptID, memberid.From(input.UserID))
		result, err := dbosutil.Retry(stepCtx, retries, logger, "password reset link not sent; trying again later", try)
		wait = result.Wait
		return result.Outcome, err
	}, dbos.WithStepName(sendResetLinkStep))
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return "", ctx.Err()
	}
	if err != nil {
		logger.WarnContext(ctx, "password reset link failed", "err", err)
		return "", err
	}
	level := slog.LevelInfo
	if outcome.Failed() {
		level = slog.LevelWarn
	}
	attrs := []slog.Attr{slog.Any("outcome", outcome)}
	if wait > 0 {
		attrs = append(attrs, slog.Duration("wait", wait))
	}
	logger.LogAttrs(ctx, level, "password reset link", attrs...)
	return outcome, nil
}

// EnqueuePasswordResetLink saves, in tx, the reset link workflow for the
// request with attemptID and the account with userID, the zero ID for none,
// on the email queue, saved as portable JSON, so it commits or rolls back
// with tx. Cancelling ctx stops its statements. It returns DBOS's error,
// after which tx is aborted and must roll back.
func (c *Client) EnqueuePasswordResetLink(ctx context.Context, tx pgx.Tx, attemptID int64, userID memberid.ID) error {
	input := PasswordResetLinkInput{AttemptID: attemptID, UserID: userID.Int64()}
	_, err := dbos.Enqueue[passwordreset.Outcome](c.client.DBOS(), emailQueue, passwordResetLinkWorkflow, input,
		portableInTx(ctx, tx)...)
	return err
}
