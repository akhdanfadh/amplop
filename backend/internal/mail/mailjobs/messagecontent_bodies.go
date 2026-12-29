package mailjobs

import (
	"context"
	"log/slog"
	"strconv"

	"github.com/dbos-inc/dbos-transact-golang/dbos"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
)

// The background body fetch's names in DBOS's tables, where enqueued runs
// and the schedule outlive the code that made them. Its runs use
// [googleQueue]; the schedule fires as [syncCron] does.
const (
	messageBodiesWorkflow         = "amplop.message-bodies"
	messageBodiesScheduleWorkflow = "amplop.message-bodies-schedule"
	messageBodiesSchedule         = "amplop.message-bodies.minutely"
)

// The body fetch's step name and its schedule's, which DBOS records for
// each run. A run an older release left unfinished resumes on this one only
// while they stay the same
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
const (
	fetchBodiesStep   = "fetch bodies"
	pickDueBodiesStep = "pick due bodies"
)

// messageBodiesScheduleSpec is the schedule of message body fetching,
// every minute as synchronization's, read in UTC.
var messageBodiesScheduleSpec = dbos.ScheduleSpec{
	ScheduleName: messageBodiesSchedule,
	Schedule:     syncCron,
	CronTimezone: "UTC",
	WorkflowName: messageBodiesScheduleWorkflow,
}

// maxBodyBatches is the most batches one body fetch run takes, amplop's
// choice: about 1,000 messages, some 12 minutes at Gmail's pace when each
// message's text comes in its first answer, longer when text comes
// separately or calls are retried. The next minute's body schedule starts
// another while bodies are still due, so a run stays short to resume and
// holds its place in [googleQueue]'s limit, if one is set, for a bounded
// number of messages.
const maxBodyBatches = 50

// MessageBodiesInput is the body fetch workflow's input: the account
// whose messages' bodies it fetches.
//
// DESIGN: The account's data is the list of what to fetch: messages
// without parts. The input names no message, so a lost or repeated run
// changes nothing but when the bodies arrive.
type MessageBodiesInput struct {
	AccountID int64
}

// MessageBodiesOutput is what a body fetch run did: how many messages'
// content it saved, and how many fetches failed for good.
type MessageBodiesOutput struct {
	Saved  int
	Failed int
}

// bodyStep is one batch's recorded result: the batch, and whether the
// account's provider work has stopped, e.g. it needs a reconnect.
type bodyStep struct {
	Batch   messagecontent.Batch
	Stopped bool
}

// messageBodiesDeduplication returns the deduplication ID of accountID's
// body fetch runs on [googleQueue]: DBOS refuses a second while one is
// queued or running, so an account has one at a time.
func messageBodiesDeduplication(accountID int64) string {
	return "message-bodies-" + strconv.FormatInt(accountID, 10)
}

// registerMessageBodies registers the body fetch workflow with messageContent.
func registerMessageBodies(w *dbosutil.Worker, messageContent *messagecontent.Service, logger *slog.Logger) {
	run := func(ctx dbos.Context, input MessageBodiesInput) (MessageBodiesOutput, error) {
		return runMessageBodies(ctx, messageContent, input, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(messageBodiesWorkflow))
}

// runMessageBodies fetches account input.AccountID's due bodies, a batch
// per step, until none are due, the account's provider work stops, or
// [maxBodyBatches] ran. It returns what it did, and a batch's error,
// logged to logger, which ends the run: the next minute's body schedule
// starts another. It returns the context's error when the worker is
// stopping.
func runMessageBodies(ctx dbos.Context, messageContent *messagecontent.Service, input MessageBodiesInput, logger *slog.Logger) (MessageBodiesOutput, error) {
	var steps []bodyStep
	for runsOn(steps) {
		step, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (bodyStep, error) {
			batch, err := messageContent.FetchDue(stepCtx, input.AccountID)
			// An account that needs a reconnect, or went, ends the run as the
			// sync's would; the sync records why.
			if err != nil && stepCtx.Err() == nil && mailsync.EndingOf(err) != mailsync.EndingRetry {
				return bodyStep{Batch: batch, Stopped: true}, nil
			}
			return bodyStep{Batch: batch}, err
		}, dbos.WithStepName(fetchBodiesStep))
		if err != nil {
			if ctx.Err() == nil {
				logger.WarnContext(ctx, "message body fetch failed", "account_id", input.AccountID, "err", err)
			}
			return bodiesOutput(steps), err
		}
		steps = append(steps, step)
	}
	return bodiesOutput(steps), nil
}

// runsOn reports whether a run whose batches so far are steps takes
// another.
func runsOn(steps []bodyStep) bool {
	if len(steps) == 0 {
		return true
	}
	last := steps[len(steps)-1]
	return len(steps) < maxBodyBatches && !last.Stopped && last.Batch.More
}

// bodiesOutput returns what a run whose batches were steps did.
func bodiesOutput(steps []bodyStep) MessageBodiesOutput {
	var output MessageBodiesOutput
	for _, step := range steps {
		output.Saved += step.Batch.Saved
		output.Failed += step.Batch.Failed
	}
	return output
}

// registerMessageBodiesSchedule registers the workflow that starts the
// body fetches messageContent picks, and schedules it every minute. It returns
// DBOS's error saving the schedule.
//
// DESIGN: A schedule of its own, not a step of the sync schedule's run,
// whose success is the heartbeat that tells members syncing works: body
// work that stalls, e.g. behind a lock on message_parts, must not make
// healthy syncing look stopped.
func registerMessageBodiesSchedule(w *dbosutil.Worker, messageContent *messagecontent.Service, logger *slog.Logger) error {
	run := func(ctx dbos.Context, _ dbos.ScheduledWorkflowInput) (int, error) {
		return startDueBodies(ctx, messageContent, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(messageBodiesScheduleWorkflow))
	return w.AddSchedule(messageBodiesScheduleSpec)
}

// startDueBodies starts a body fetch on [googleQueue] for each account
// messageContent picks, keeping one queued or running, as steps of the schedule
// run ctx, and returns how many it asked for. It returns the error
// picking, logged to logger; an enqueue that fails is logged and the rest
// go on. Either is left for the next minute's run.
//
// DESIGN: A minute's schedule, rather than the end of a sync run or a job
// saved with each page: bodies never share the account's pace with a full
// sync's copy, and a quiet account, which gets no sync run, still has a
// run that ended at its limit or failed started again within a minute.
func startDueBodies(ctx dbos.Context, messageContent *messagecontent.Service, logger *slog.Logger) (int, error) {
	accounts, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) ([]int64, error) {
		return messageContent.DueAccounts(stepCtx)
	}, dbos.WithStepName(pickDueBodiesStep))
	if err != nil {
		if ctx.Err() == nil {
			logger.WarnContext(ctx, "message body check failed", "err", err)
		}
		return 0, err
	}
	started := 0
	for _, accountID := range accounts {
		_, err := dbos.Enqueue[MessageBodiesOutput](ctx, googleQueue, messageBodiesWorkflow, MessageBodiesInput{AccountID: accountID},
			dbos.WithEnqueueDeduplicationID(messageBodiesDeduplication(accountID)), //nolint:forbidigo // After a restore the schedule saves it again.
			dbos.WithEnqueueDeduplicationPolicy(dbos.DeduplicationPolicyReturnExisting))
		if ctx.Err() != nil {
			return started, ctx.Err()
		}
		if err != nil {
			logger.WarnContext(ctx, "message body fetch not started", "account_id", accountID, "err", err)
			continue
		}
		started++
	}
	return started, nil
}
