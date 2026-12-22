package outgoingmessage

import (
	"context"
	"errors"
	"fmt"
	"time"
	"uuid"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/emailaddress"
)

// Preparation is what [Service.PrepareSend] found.
type Preparation struct {
	// Status is the message's status: [StatusWaiting] when sending goes on,
	// anything else when the message has ended, or empty when it is gone.
	Status Status
	// HistoryID is Gmail's position in the mailbox before the send.
	HistoryID string
}

// PrepareSend reads message messageID and, while it waits, notes Gmail's
// position in the mailbox, from which [Service.CheckSent] looks. It ends the
// message failed when the account cannot send. It returns the message's
// status and the position, or an error that may pass.
func (s *Service) PrepareSend(ctx context.Context, messageID uuid.UUID) (Preparation, error) {
	// 1. Stop for a message that ended or went.
	message, err := s.storage.ReadOutgoingMessageToSend(ctx, messageID)
	if errors.Is(err, ErrNotFound) {
		return Preparation{}, nil
	}
	if err != nil {
		return Preparation{}, err
	}
	if message.Status != StatusWaiting {
		return Preparation{Status: message.Status}, nil
	}

	// 2. Read the mailbox, with a token whose stop errors end the message.
	token, err := s.accounts.Token(ctx, message.ConnectedAccountID)
	if status, stopped, err := s.stopped(ctx, messageID, err, StatusFailed); stopped {
		return Preparation{Status: status}, err
	}
	mailbox, err := s.connector.Mailbox(ctx, token)
	if err != nil {
		return Preparation{}, fmt.Errorf("read mailbox: %w", err)
	}
	return Preparation{Status: StatusWaiting, HistoryID: mailbox.HistoryID}, nil
}

// SendPrepared sends message messageID once, if it waits, after checking
// that Gmail names the account by the message's From. It ends the message
// failed when the account cannot send, or when the address differs, saving
// Gmail's on the account. It returns the message's status: [StatusSending]
// when the send went unanswered, so only [Service.CheckSent] can tell whether
// it was sent, and empty when the message is gone. It returns an error, with
// the message waiting again, when the message was not sent and trying again
// may work.
func (s *Service) SendPrepared(ctx context.Context, messageID uuid.UUID) (Status, error) {
	// 1. Stop for a message that ended or went, or whose send may have
	// reached Gmail before a crash.
	message, err := s.storage.ReadOutgoingMessageToSend(ctx, messageID)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if message.Status != StatusWaiting {
		return message.Status, nil
	}

	// 2. Build the message and take a token before marking it sending, so a
	// failure here leaves it waiting.
	raw, err := compose(message)
	if err != nil {
		return "", fmt.Errorf("compose message: %w", err)
	}
	token, err := s.accounts.Token(ctx, message.ConnectedAccountID)
	if status, stopped, err := s.stopped(ctx, messageID, err, StatusFailed); stopped {
		return status, err
	}

	// 3. Refuse to send from another address than the member saw: Gmail
	// would send from the account's address, or an alias, without telling.
	// Saving Gmail's address shows the member the new one next time.
	mailbox, err := s.connector.Mailbox(ctx, token)
	if err != nil {
		return "", fmt.Errorf("read mailbox: %w", err)
	}
	current, err := emailaddress.Parse(mailbox.Email)
	if err != nil {
		return "", fmt.Errorf("gmail's address for the account: %w", err)
	}
	if from, err := emailaddress.Parse(message.From); err != nil || from != current {
		return s.end(ctx, messageID, Transition{Status: StatusFailed, Failure: FailureSenderChanged, SenderEmail: current})
	}

	// 4. Mark it sending before the request, so a crash during it is
	// checked, never sent again. The member's deactivation is read again
	// here, so one that committed since the token's last read stops the
	// send.
	marked := false
	latest, err := s.storage.UpdateOutgoingMessage(ctx, messageID, func(state SendState) (Transition, bool, error) {
		marked = false
		switch {
		case state.Status != StatusWaiting:
			return Transition{}, false, nil
		case state.SenderDeactivated:
			return Transition{Status: StatusFailed, Failure: FailureDeactivated}, true, nil
		}
		marked = true
		return Transition{Status: StatusSending}, true, nil
	})
	if err != nil || !marked {
		return statusOf(latest, err), ignoreGone(err)
	}

	// 5. Send, and save what Gmail answered. From here a stop, e.g. the
	// worker shutting down, cancels neither: cutting the request off would
	// leave the message sending, and the check would end a send Gmail
	// answered, or one that never left, unknown. The request keeps the
	// provider's own deadline; a worker killed meanwhile resumes the step,
	// which finds the message sending and checks it.
	ctx = context.WithoutCancel(ctx)
	sent, err := s.connector.Send(ctx, token, raw, message.ProviderThreadID)
	status, failure, answered := afterSend(err)
	if !answered {
		// Unanswered: the message stays sending for the check.
		return StatusSending, nil
	}
	next := Transition{Status: status, Failure: failure}
	if status == StatusSent {
		next.Sent, next.SentAt = sent, s.sentAt(sent)
	}
	saved, saveErr := s.end(ctx, messageID, next)
	if status == StatusWaiting {
		// Not sent, and another try may work: the job repeats the step.
		return saved, errors.Join(err, saveErr)
	}
	return saved, saveErr
}

// afterSend returns what err, Gmail's answer to a send, makes of the
// message: sent with none, failed with its reason when Gmail refused it or
// its sending limit is reached, and waiting when it was not sent and
// another try may work. It returns false for any other answer, which says
// nothing of the message, so it stays sending for the check.
func afterSend(err error) (Status, Failure, bool) {
	switch {
	case err == nil:
		return StatusSent, "", true
	case errors.Is(err, ErrRefused):
		return StatusFailed, FailureRefused, true
	case errors.Is(err, ErrSendingLimit):
		return StatusFailed, FailureSendingLimit, true
	case errors.Is(err, ErrNotSent):
		return StatusWaiting, "", true
	}
	return StatusSending, "", false
}

// CheckSent looks in Sent for message messageID after an unanswered send,
// from historyID, Gmail's position before it. It ends the message sent when
// Gmail has it, and unknown when the check finds nothing or cannot tell. It
// returns the message's status, empty when the message is gone, or an error
// that may pass.
func (s *Service) CheckSent(ctx context.Context, messageID uuid.UUID, historyID string) (Status, error) {
	// 1. Stop for a message that ended or went.
	message, err := s.storage.ReadOutgoingMessageToSend(ctx, messageID)
	if errors.Is(err, ErrNotFound) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if message.Status != StatusSending {
		return message.Status, nil
	}

	// 2. Look for it. Without a token the check cannot tell.
	token, err := s.accounts.Token(ctx, message.ConnectedAccountID)
	if status, stopped, err := s.stopped(ctx, messageID, err, StatusUnknown); stopped {
		return status, err
	}
	sent, err := s.connector.FindSent(ctx, token, historyID, message.AmplopMessageID)
	status, ended := afterCheck(err)
	if !ended {
		return "", fmt.Errorf("find sent message: %w", err)
	}
	next := Transition{Status: status}
	if status == StatusSent {
		next.Sent, next.SentAt = sent, s.sentAt(sent)
	}
	return s.end(ctx, messageID, next)
}

// afterCheck returns what err, the answer of a look in Sent, makes of the
// message: sent when Gmail has it, and unknown when the look found nothing
// or could not read everything, as not finding it does not prove Gmail
// never took it. It returns false for an error that may pass.
func afterCheck(err error) (Status, bool) {
	switch {
	case err == nil:
		return StatusSent, true
	case errors.Is(err, ErrSentNotFound), errors.Is(err, ErrCheckIncomplete):
		return StatusUnknown, true
	}
	return "", false
}

// GiveUpSend ends message messageID after a step kept failing: failed when
// it was waiting, unknown when it was being sent. It returns the message's
// status, empty when it is gone.
func (s *Service) GiveUpSend(ctx context.Context, messageID uuid.UUID) (Status, error) {
	ended, err := s.storage.UpdateOutgoingMessage(ctx, messageID, func(state SendState) (Transition, bool, error) {
		if !inProgress(state.Status) {
			return Transition{}, false, nil
		}
		status, failure := givenUp(state.Status)
		return Transition{Status: status, Failure: failure}, true, nil
	})
	return statusOf(ended, err), ignoreGone(err)
}

// givenUp returns what giving up makes of a message in status, waiting or
// sending: failed when it waits, so it was not sent, and unknown when it is
// sending, so it may have been. Any other status stays.
func givenUp(status Status) (Status, Failure) {
	switch status {
	case StatusWaiting:
		return StatusFailed, FailureGaveUp
	case StatusSending:
		return StatusUnknown, ""
	}
	return status, ""
}

// inProgress reports whether a message in status has not ended: it waits
// or is being sent.
func inProgress(status Status) bool {
	return status == StatusWaiting || status == StatusSending
}

// stopped handles err, from [connectedaccount.Service.Token] for message
// messageID's account. When err stops all work for the account, it ends
// the message as status, failed with the reason or unknown, and returns its
// status and true; when the account, and so the message, is gone, it
// returns empty and true. It returns false for no error, and wraps any
// other error, which may pass.
func (s *Service) stopped(ctx context.Context, messageID uuid.UUID, err error, status Status) (Status, bool, error) {
	if err == nil {
		return "", false, nil
	}
	if errors.Is(err, connectedaccount.ErrNotFound) {
		return "", true, nil
	}
	failure, ok := stopFailure(err)
	if !ok {
		return "", true, fmt.Errorf("access token: %w", err)
	}
	next := Transition{Status: status}
	if status == StatusFailed {
		next.Failure = failure
	}
	ended, err := s.end(ctx, messageID, next)
	return ended, true, err
}

// sentAt returns when a message Gmail took was sent: Gmail's own time for
// it when the answer gives one, e.g. a check run minutes later, and now
// otherwise, when Gmail has just answered the send.
func (s *Service) sentAt(sent Sent) *time.Time {
	at := sent.At
	if at.IsZero() {
		at = s.now()
	}
	at = at.UTC()
	return &at
}

// end saves next for message messageID unless it already ended, and returns
// its status, empty when it is gone.
func (s *Service) end(ctx context.Context, messageID uuid.UUID, next Transition) (Status, error) {
	ended, err := s.storage.UpdateOutgoingMessage(ctx, messageID, func(state SendState) (Transition, bool, error) {
		if !inProgress(state.Status) {
			return Transition{}, false, nil
		}
		return next, true, nil
	})
	return statusOf(ended, err), ignoreGone(err)
}

// stopFailure returns the failure for err, an error of
// [connectedaccount.Service.Token] that stops all work for the account, and
// whether it is one.
func stopFailure(err error) (Failure, bool) {
	switch {
	case errors.Is(err, connectedaccount.ErrNeedsReconnect):
		return FailureNeedsReconnect, true
	case errors.Is(err, connectedaccount.ErrTokenUnreadable):
		return FailureTokenUnreadable, true
	case errors.Is(err, connectedaccount.ErrDeactivated):
		return FailureDeactivated, true
	}
	return "", false
}

// statusOf returns message's status, or empty when err says it is gone.
func statusOf(message Message, err error) Status {
	if err != nil {
		return ""
	}
	return message.Status
}

// ignoreGone returns err, or nil when it says the message is gone.
func ignoreGone(err error) error {
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}
