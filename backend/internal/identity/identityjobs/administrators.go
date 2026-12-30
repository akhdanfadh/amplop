package identityjobs

import (
	"context"
	"errors"
	"log/slog"
	"slices"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"amplop/internal/identity/systememail"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/util/memberid"
)

// recipientOutcome is how the notice to one administrator ended, as the
// workflow's output records it.
type recipientOutcome struct {
	UserID  int64
	Outcome systememail.Outcome
}

// administratorsNotice is a notice a workflow emails to every active
// administrator.
type administratorsNotice struct {
	name  string // starts each log line, e.g. "recovery notice"
	first int64  // the user ID to send to before the others, 0 for none
	list  func(ctx context.Context) ([]memberid.ID, error)
	send  func(ctx context.Context, recipientID memberid.ID) (systememail.Outcome, error)
}

// emailAdministrators lists the active administrators, then sends each
// notice, retrying the list and each send as waits says. It logs to logger,
// by user ID and adding no address itself, each failed try that another
// follows and each outcome, and returns the outcomes. A send that runs out of
// retries does not stop the others; it returns their errors joined, or the
// list's error. It returns ctx's error when the worker is stopping.
//
// DESIGN: one step lists the administrators, then one step sends to each.
// DBOS records the list, by ID only, and each finished send, so a resumed
// run sends to the same administrators and skips those already done. A
// send is not repeat-safe: one that succeeded just before a crash runs
// again, as does an unconfirmed one, which is retried on purpose; a second
// copy of a notice costs less than none. The steps are recorded in each
// caller's run, and a caller may have steps after them, so a step added,
// removed, or renamed here changes every caller's saved runs.
func emailAdministrators(ctx dbos.Context, notice administratorsNotice, waits Waits, logger *slog.Logger) ([]recipientOutcome, error) {
	// DBOS records the list, so a resumed run gets this one back instead of
	// listing again.
	admins, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) ([]int64, error) {
		return dbosutil.Retry(stepCtx, waits.StorageRetries, logger, notice.name+" administrators not listed; trying again later",
			func(tryCtx context.Context) ([]int64, error) { return administratorIDs(tryCtx, notice.list) })
	}, dbos.WithStepName("list administrators"))
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return nil, ctx.Err()
	}
	if err != nil {
		logger.WarnContext(ctx, notice.name+" failed", "err", err)
		return nil, err
	}

	// 1. Move the first one up. The list is recorded, so this order is the
	// same on every resume.
	if i := slices.Index(admins, notice.first); i > 0 {
		admins = slices.Insert(slices.Delete(admins, i, i+1), 0, notice.first)
	}

	// 2. Send to each in turn. A resumed run gets the finished sends' outcomes
	// back from DBOS and runs only the rest.
	var outcomes []recipientOutcome
	var failures []error
	for _, admin := range admins {
		logger := logger.With("user_id", admin)
		outcome, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (systememail.Outcome, error) {
			return dbosutil.Retry(stepCtx, waits.NoticeRetries, logger, notice.name+" not sent; trying again later",
				func(tryCtx context.Context) (systememail.Outcome, error) {
					return notice.send(tryCtx, memberid.From(admin))
				})
		}, dbos.WithStepName("send notice"))
		if ctx.Err() != nil {
			// The worker is stopping; the next one resumes at this send.
			return outcomes, ctx.Err()
		}
		if err != nil {
			logger.WarnContext(ctx, notice.name+" failed", "err", err)
			failures = append(failures, err)
			continue
		}

		level := slog.LevelInfo
		if outcome.Failed() {
			level = slog.LevelWarn
		}
		logger.Log(ctx, level, notice.name, "outcome", outcome)
		outcomes = append(outcomes, recipientOutcome{UserID: admin, Outcome: outcome})
	}

	// 3. Fail if any send gave up, after every other was tried.
	return outcomes, errors.Join(failures...)
}

// administratorIDs returns the IDs list returns, as int64 values, or its
// error.
func administratorIDs(ctx context.Context, list func(context.Context) ([]memberid.ID, error)) ([]int64, error) {
	admins, err := list(ctx)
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
