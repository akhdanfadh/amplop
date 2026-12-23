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

// PasswordChangedNoticeInput is the password changed notice workflow's
// input: the user whose password a reset link changed, and when. The step
// reads the address when it runs, so the input holds no personal data.
type PasswordChangedNoticeInput struct {
	UserID    int64
	ChangedAt time.Time
}

// passwordChangedNotices sends password changed notices, e.g.
// [passwordreset.Notices].
type passwordChangedNotices interface {
	Send(ctx context.Context, userID int64, changedAt time.Time) (passwordreset.Outcome, error)
}

// registerPasswordChangedNotice registers the workflow that sends password
// changed notices with notices, or nothing when notices is nil.
func registerPasswordChangedNotice(w *dbosutil.Worker, notices passwordChangedNotices, retries dbosutil.Retries, logger *slog.Logger) error {
	if notices == nil {
		return nil
	}
	run := func(ctx dbos.Context, input PasswordChangedNoticeInput) (passwordreset.Outcome, error) {
		return runPasswordChangedNotice(ctx, notices, input, retries, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(passwordChangedNoticeWorkflow))
	return w.Listen(emailQueue)
}

// runPasswordChangedNotice sends the notice of input's change, retrying as
// retries says, logs the outcome to logger by user ID, adding no address
// itself, and returns it, or the send's error once its retries run out.
func runPasswordChangedNotice(ctx dbos.Context, notices passwordChangedNotices, input PasswordChangedNoticeInput, retries dbosutil.Retries, logger *slog.Logger) (passwordreset.Outcome, error) {
	// A send is not repeat-safe: one that succeeded just before a crash runs
	// again, as does an unconfirmed one, which is retried on purpose; a
	// second copy of this notice costs less than none.
	outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (passwordreset.Outcome, error) {
		return notices.Send(stepCtx, input.UserID, input.ChangedAt)
	}, append(retries.Options(), dbos.WithStepName("send notice"))...)
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return "", ctx.Err()
	}
	if err != nil {
		logger.WarnContext(ctx, "password changed notice failed", "user_id", input.UserID, "err", err)
		return "", err
	}
	level := slog.LevelInfo
	if outcome.Failed() {
		level = slog.LevelWarn
	}
	logger.Log(ctx, level, "password changed notice", "user_id", input.UserID, "outcome", outcome)
	return outcome, nil
}

// EnqueuePasswordChangedNotice saves, in tx, the password changed notice
// workflow for the user with userID and the change at changedAt on the
// email queue, so it commits or rolls back with tx. Cancelling ctx stops
// its statements. It returns DBOS's error, after which tx is aborted and
// must roll back.
func (c *Client) EnqueuePasswordChangedNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID, changedAt time.Time) error {
	input := PasswordChangedNoticeInput{UserID: userID.Int64(), ChangedAt: changedAt}
	_, err := dbos.Enqueue[passwordreset.Outcome](c.client.DBOS(), emailQueue, passwordChangedNoticeWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}
