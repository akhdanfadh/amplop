package mailjobs

import (
	"context"
	"log/slog"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/outgoingmessage"
)

// outgoingMessageWorkflow names the send job in DBOS's tables, where
// enqueued runs outlive the code that made them. Its runs use
// [googleSendQueue].
const outgoingMessageWorkflow = "amplop.outgoing-message"

// The send job's step names, which DBOS records for each run: the first
// three in this order, and a give up after any of them. A run an older
// release left unfinished resumes on this one only while they stay the same
// (https://docs.dbos.dev/golang/tutorials/upgrading-workflows).
const (
	prepareSendStep = "prepare send"
	sendMessageStep = "send message"
	checkSentStep   = "check sent"
	giveUpStep      = "give up"
)

// OutgoingMessageInput is the send workflow's input: the message to send.
// The steps read the message and a token when they run, so the input holds
// neither content nor secret.
type OutgoingMessageInput struct {
	MessageID uuid.UUID
}

// outgoingMessageWorkflowID returns the send workflow's ID for the message
// messageID, so a message is sent by one workflow.
func outgoingMessageWorkflowID(messageID uuid.UUID) string {
	return outgoingMessageWorkflow + "/" + messageID.String()
}

// registerOutgoingMessage registers the workflow that sends messages with
// messages, and has w take runs from [googleSendQueue].
func registerOutgoingMessage(w *dbosutil.Worker, messages *outgoingmessage.Service, waits Waits, logger *slog.Logger) error {
	run := func(ctx dbos.Context, input OutgoingMessageInput) (outgoingmessage.Status, error) {
		return runOutgoingMessage(ctx, messages, input, waits, logger)
	}
	dbos.RegisterWorkflow(w.Context(), run, dbos.WithWorkflowName(outgoingMessageWorkflow))
	return w.Listen(googleSendQueue)
}

// runOutgoingMessage sends input's message, waiting and retrying as waits
// says, logs the status it ends with to logger by message ID, adding nothing
// of its content, and returns the status, empty when the message went. When a
// step keeps failing it ends the message with
// [outgoingmessage.Service.GiveUpSend], trying until that is saved.
func runOutgoingMessage(ctx dbos.Context, messages *outgoingmessage.Service, input OutgoingMessageInput, waits Waits, logger *slog.Logger) (outgoingmessage.Status, error) {
	id := input.MessageID
	options := func(name string, policy dbosutil.Retries) []dbos.StepOption {
		return append(policy.Options(), dbos.WithStepName(name))
	}

	// 1. Note Gmail's position before sending, which the check needs.
	prepared, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (outgoingmessage.Preparation, error) {
		return messages.PrepareSend(stepCtx, id)
	}, options(prepareSendStep, waits.SendRetries)...)
	if ctx.Err() != nil {
		// The worker is stopping; the next one resumes at this step.
		return "", ctx.Err()
	}
	if err != nil {
		return giveUp(ctx, messages, id, err, waits, logger)
	}
	if prepared.Status != outgoingmessage.StatusWaiting {
		return logOutcome(ctx, logger, id, prepared.Status), nil
	}

	// 2. Send. A step run again after a crash finds the message sending
	// and leaves it for the check.
	status, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (outgoingmessage.Status, error) {
		return messages.SendPrepared(stepCtx, id)
	}, options(sendMessageStep, waits.SendRetries)...)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return giveUp(ctx, messages, id, err, waits, logger)
	}
	if status != outgoingmessage.StatusSending {
		return logOutcome(ctx, logger, id, status), nil
	}

	// 3. Unanswered: wait, then look for the message in Sent.
	if _, err := dbos.Sleep(ctx, waits.CheckDelay); err != nil {
		return "", err
	}
	status, err = dbos.RunAsStep(ctx, func(stepCtx context.Context) (outgoingmessage.Status, error) {
		return messages.CheckSent(stepCtx, id, prepared.HistoryID)
	}, options(checkSentStep, waits.CheckRetries)...)
	if ctx.Err() != nil {
		return "", ctx.Err()
	}
	if err != nil {
		return giveUp(ctx, messages, id, err, waits, logger)
	}
	return logOutcome(ctx, logger, id, status), nil
}

// giveUp logs cause, the error a step kept returning, ends message id with
// [outgoingmessage.Service.GiveUpSend], retrying as [Waits.SendRetries]
// says and waiting [Waits.GiveUpDelay] between rounds of retries until it
// is saved, and returns the status it ends with. It returns an error only
// when the worker stops.
//
// DESIGN: a run that ended with an error is not resumed, so returning one
// here would leave the message waiting or sending for good.
func giveUp(ctx dbos.Context, messages *outgoingmessage.Service, id uuid.UUID, cause error, waits Waits, logger *slog.Logger) (outgoingmessage.Status, error) {
	logger.WarnContext(ctx, "outgoing message step failed", "message_id", id, "err", cause)
	for {
		status, err := dbos.RunAsStep(ctx, func(stepCtx context.Context) (outgoingmessage.Status, error) {
			return messages.GiveUpSend(stepCtx, id)
		}, append(waits.SendRetries.Options(), dbos.WithStepName(giveUpStep))...)
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if err == nil {
			return logOutcome(ctx, logger, id, status), nil
		}
		logger.WarnContext(ctx, "outgoing message give up failed", "message_id", id, "err", err)
		if _, err := dbos.Sleep(ctx, waits.GiveUpDelay); err != nil {
			return "", err
		}
	}
}

// logOutcome logs status, the one message id ended with, to logger, and
// returns it: at info for a message that was sent, or that went meanwhile and
// has no status, and otherwise as a warning, also when it failed for a reason
// only the member can act on, e.g. an account to reconnect (#175 tracks
// logging the reason, at a level of its own).
func logOutcome(ctx context.Context, logger *slog.Logger, id uuid.UUID, status outgoingmessage.Status) outgoingmessage.Status {
	level := slog.LevelInfo
	if status != outgoingmessage.StatusSent && status != "" {
		level = slog.LevelWarn
	}
	logger.Log(ctx, level, "outgoing message", "message_id", id, "status", status)
	return status
}

// EnqueueOutgoingMessage saves, in tx, the send workflow for the outgoing
// message with messageID on the Google send queue, so it commits or rolls
// back with tx. The workflow's ID is the message's, so the message has one
// send. Cancelling ctx stops its statements. It returns DBOS's error, after
// which tx is aborted and must roll back.
func (c *Client) EnqueueOutgoingMessage(ctx context.Context, tx pgx.Tx, messageID uuid.UUID) error {
	input := OutgoingMessageInput{MessageID: messageID}
	_, err := dbos.Enqueue[outgoingmessage.Status](c.client.DBOS(), googleSendQueue, outgoingMessageWorkflow, input,
		append(dbosutil.InTx(ctx, tx), dbos.WithEnqueueWorkflowID(outgoingMessageWorkflowID(messageID)))...)
	return err
}
