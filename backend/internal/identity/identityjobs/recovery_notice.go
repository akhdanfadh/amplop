package identityjobs

import (
	"context"
	"log/slog"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/recovery"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/util/memberid"
)

// recoveryNoticeWorkflow names the recovery notice in DBOS's tables, where
// enqueued runs outlive the code that made them. Its runs use [emailQueue].
const recoveryNoticeWorkflow = "amplop.recovery-notice"

// RecoveryNoticeInput is the recovery notice workflow's input: the
// recovered administrator's ID and when the recovery happened. Steps read
// addresses when they run, so the input holds no personal data and stays
// valid if an address changes.
type RecoveryNoticeInput struct {
	UserID      int64
	RecoveredAt time.Time
}

// registerRecoveryNotice registers the workflow that sends recovery notices
// with notices.
func registerRecoveryNotice(w *dbosutil.Worker, notices *recovery.Service, waits Waits, logger *slog.Logger) error {
	run := func(ctx dbos.Context, input RecoveryNoticeInput) ([]recipientOutcome, error) {
		return runRecoveryNotice(ctx, notices, input, waits, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(recoveryNoticeWorkflow))
	return w.Listen(emailQueue)
}

// runRecoveryNotice emails every active administrator the notice of input's
// recovery, the recovered one first, as [emailAdministrators] does, and
// returns what it returns.
func runRecoveryNotice(ctx dbos.Context, notices *recovery.Service, input RecoveryNoticeInput, waits Waits, logger *slog.Logger) ([]recipientOutcome, error) {
	return emailAdministrators(ctx, administratorsNotice{
		name: "recovery notice",
		// The recovered administrator's notice says what to do, so it should
		// not wait behind the others' retries.
		first: input.UserID,
		list:  notices.Administrators,
		send: func(ctx context.Context, recipientID memberid.ID) (systememail.Outcome, error) {
			outcome, err := notices.Send(ctx, memberid.From(input.UserID), input.RecoveredAt, recipientID)
			return systememail.Outcome(outcome), err
		},
	}, waits, logger.With("recovered_id", input.UserID))
}

// EnqueueRecoveryNotice saves, in tx, the recovery notice workflow for the
// recovery of the user with userID at recoveredAt on the email queue, saved
// as portable JSON, so it commits or rolls back with tx. Cancelling ctx stops
// its statements. It returns DBOS's error, after which tx is aborted and must
// roll back.
func (c *Client) EnqueueRecoveryNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID, recoveredAt time.Time) error {
	input := RecoveryNoticeInput{UserID: userID.Int64(), RecoveredAt: recoveredAt}
	_, err := dbos.Enqueue[[]recipientOutcome](c.client.DBOS(), emailQueue, recoveryNoticeWorkflow, input,
		portableInTx(ctx, tx)...)
	return err
}
