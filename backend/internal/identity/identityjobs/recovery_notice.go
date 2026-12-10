package identityjobs

import (
	"context"
	"errors"
	"log/slog"
	"slices"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/recovery"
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

// recoveryNotices lists and sends recovery notices, e.g.
// [recovery.Service].
type recoveryNotices interface {
	Administrators(ctx context.Context) ([]memberid.ID, error)
	Send(ctx context.Context, recoveredID memberid.ID, recoveredAt time.Time, recipientID memberid.ID) (recovery.NoticeOutcome, error)
}

// recipientOutcome is how the notice to one administrator ended, as the
// workflow's output records it.
type recipientOutcome struct {
	UserID  int64
	Outcome recovery.NoticeOutcome
}

// registerRecoveryNotice registers the workflow that sends recovery notices
// with notices, or nothing when notices is nil.
//
// DESIGN: one step lists the administrators, then one step sends to each.
// DBOS records the list, by ID only, and each finished send, so a resumed
// run sends to the same administrators and skips those already done. A
// send is not repeat-safe: one that succeeded just before a crash runs
// again, as does an unconfirmed one, which is retried on purpose; a second
// copy of this notice costs less than none.
func registerRecoveryNotice(w *dbosutil.Worker, notices recoveryNotices, waits Waits, logger *slog.Logger) error {
	if notices == nil {
		return nil
	}
	run := func(ctx dbos.Context, input RecoveryNoticeInput) ([]recipientOutcome, error) {
		return runRecoveryNotice(ctx, notices, input, waits, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(recoveryNoticeWorkflow))
	return w.Listen(emailQueue)
}

// runRecoveryNotice lists the active administrators, then sends each the
// notice of input's recovery, the recovered one first, retrying the list
// and each send as waits says. It logs each outcome to logger by user ID,
// adding no address itself, and returns them. A send that runs out of
// retries does not stop the others; it returns their errors joined, or the
// list's error.
func runRecoveryNotice(ctx dbos.Context, notices recoveryNotices, input RecoveryNoticeInput, waits Waits, logger *slog.Logger) ([]recipientOutcome, error) {
	// 1. List the administrators. DBOS records the list, so a resumed run
	// gets this one back instead of listing again.
	admins, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) ([]int64, error) {
		return listAdministrators(stepCtx, notices)
	}, append(waits.ListRetries.Options(), dbos.WithStepName("list administrators"))...)
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return nil, ctx.Err()
	}
	if err != nil {
		logger.WarnContext(ctx, "recovery notice failed", "recovered_id", input.UserID, "err", err)
		return nil, err
	}

	// 2. Put the recovered administrator first: their notice says what to
	// do, so it should not wait behind the others' retries. The list is
	// recorded, so this order is the same on every resume.
	if i := slices.Index(admins, input.UserID); i > 0 {
		admins = slices.Insert(slices.Delete(admins, i, i+1), 0, input.UserID)
	}

	// 3. Send to each in turn. A resumed run gets the finished sends' outcomes
	// back from DBOS and runs only the rest.
	var outcomes []recipientOutcome
	var failures []error
	for _, admin := range admins {
		outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (recovery.NoticeOutcome, error) {
			return notices.Send(stepCtx, memberid.From(input.UserID), input.RecoveredAt, memberid.From(admin))
		}, append(waits.NoticeRetries.Options(), dbos.WithStepName("send notice"))...)
		if ctx.Err() != nil {
			// The worker is stopping; the next one resumes at this send.
			return outcomes, ctx.Err()
		}
		if err != nil {
			logger.WarnContext(ctx, "recovery notice failed", "recovered_id", input.UserID, "user_id", admin, "err", err)
			failures = append(failures, err)
			continue
		}

		level := slog.LevelInfo
		if outcome != recovery.NoticeSent {
			level = slog.LevelWarn
		}
		logger.Log(ctx, level, "recovery notice", "recovered_id", input.UserID, "user_id", admin, "outcome", outcome)
		outcomes = append(outcomes, recipientOutcome{UserID: admin, Outcome: outcome})
	}

	// 4. Fail the run if any send gave up, after every other was tried.
	return outcomes, errors.Join(failures...)
}

// listAdministrators returns the IDs of the administrators notices lists,
// as int64 values, or its error.
func listAdministrators(ctx context.Context, notices recoveryNotices) ([]int64, error) {
	admins, err := notices.Administrators(ctx)
	if err != nil {
		return nil, err
	}
	// DBOS records the list, and a run saved before an upgrade is read
	// back after it, so the saved form stays a plain int64.
	ids := make([]int64, 0, len(admins))
	for _, admin := range admins {
		ids = append(ids, admin.Int64())
	}
	return ids, nil
}

// EnqueueRecoveryNotice saves, in tx, the recovery notice workflow for the
// recovery of the user with userID at recoveredAt on the email queue, so it
// commits or rolls back with tx. Cancelling ctx stops its statements. It
// returns DBOS's error, after which tx is aborted and must roll back.
func (c *Client) EnqueueRecoveryNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID, recoveredAt time.Time) error {
	input := RecoveryNoticeInput{UserID: userID.Int64(), RecoveredAt: recoveredAt}
	_, err := dbos.Enqueue[[]recipientOutcome](c.client.DBOS(), emailQueue, recoveryNoticeWorkflow, input,
		dbosutil.InTx(ctx, tx)...)
	return err
}
