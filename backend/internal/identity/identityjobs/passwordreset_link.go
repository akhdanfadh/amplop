package identityjobs

import (
	"context"
	"log/slog"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/passwordreset"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/util/memberid"
)

// passwordResetLinkWorkflow names the reset link job in DBOS's tables, where
// enqueued runs outlive the code that made them. Its runs use [emailQueue].
const passwordResetLinkWorkflow = "amplop.password-reset-link"

// PasswordResetLinkInput is the reset link workflow's input: the request's
// attempt and the ID of the account with the requested email, 0 for none.
// The request looked the ID up, so the input holds no email, and the step
// reads the address when it runs.
type PasswordResetLinkInput struct {
	AttemptID int64
	UserID    int64
}

// passwordResetLinks saves and sends reset links, e.g.
// [passwordreset.Links].
type passwordResetLinks interface {
	Send(ctx context.Context, attemptID, userID int64) (passwordreset.Outcome, error)
}

// registerPasswordResetLink registers the workflow that sends reset links
// with links, or nothing when links is nil.
func registerPasswordResetLink(w *dbosutil.Worker, links passwordResetLinks, retries dbosutil.Retries, logger *slog.Logger) error {
	if links == nil {
		return nil
	}
	run := func(ctx dbos.Context, input PasswordResetLinkInput) (passwordreset.Outcome, error) {
		return runPasswordResetLink(ctx, links, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(passwordResetLinkWorkflow))
	return w.Listen(emailQueue)
}

// runPasswordResetLink sends the link input's request asked for, if its
// account may reset, retrying as retries says, logs the outcome to logger by
// attempt and user ID, adding no address itself, and returns it, or the
// send's error once its retries run out.
func runPasswordResetLink(ctx dbos.Context, links passwordResetLinks, input PasswordResetLinkInput, retries dbosutil.Retries, logger *slog.Logger) (passwordreset.Outcome, error) {
	// One step saves the link and sends it: the secret it makes may not be
	// recorded for a later step. It is not repeat-safe: one that succeeded
	// just before a crash runs again, as does an unconfirmed one, which is
	// retried on purpose; a second working link costs less than none.
	outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (passwordreset.Outcome, error) {
		return links.Send(stepCtx, input.AttemptID, input.UserID)
	}, append(retries.Options(), dbos.WithStepName("send link"))...)
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return "", ctx.Err()
	}
	if err != nil {
		logger.WarnContext(ctx, "password reset link failed", "attempt_id", input.AttemptID, "user_id", input.UserID, "err", err)
		return "", err
	}
	level := slog.LevelInfo
	if outcome.Failed() {
		level = slog.LevelWarn
	}
	logger.Log(ctx, level, "password reset link", "attempt_id", input.AttemptID, "user_id", input.UserID, "outcome", outcome)
	return outcome, nil
}

// EnqueuePasswordResetLink saves, in tx, the reset link workflow for the
// request with attemptID and the account with userID, the zero ID for none,
// on the email queue, so it commits or rolls back with tx. Cancelling ctx
// stops its statements. It returns DBOS's error, after which tx is aborted
// and must roll back.
func (c *Client) EnqueuePasswordResetLink(ctx context.Context, tx pgx.Tx, attemptID int64, userID memberid.ID) error {
	input := PasswordResetLinkInput{AttemptID: attemptID, UserID: userID.Int64()}
	_, err := dbos.Enqueue[passwordreset.Outcome](c.client.DBOS(), emailQueue, passwordResetLinkWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}
