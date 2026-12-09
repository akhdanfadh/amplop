package systememail

import (
	"context"
	"errors"
	"time"

	"amplop/internal/util/sensitive"
)

const (
	testMessagePurpose = "test message"
	testMessageSubject = "Test message from amplop"
	testMessageBody    = "This is a test message from amplop. An administrator sent it from\n" +
		"amplop's settings.\n\n" +
		"If you can read this, the system email settings work. You don't need to reply.\n"
)

// TestMessageResult is whether the server accepted the test message. Reason
// names the failed step when it did not.
type TestMessageResult struct {
	Accepted bool
	Reason   Reason
}

// SendTestMessage sends a test message to recipient with the saved settings
// and records whether they passed. It returns [emailaddress.ErrInvalid] for
// an invalid recipient and [ErrNotConfigured] when nothing is saved, both
// without changing the tested time, and [ErrPasswordUnreadable], after
// clearing the tested time of the settings it read, when the password cannot
// be decrypted. It returns other errors when the settings cannot be read,
// the send fails for a reason other than the server or network, or the
// result cannot be recorded.
func (s *Service) SendTestMessage(ctx context.Context, recipient string) (TestMessageResult, error) {
	revision, err := s.Send(ctx, Outgoing{
		Purpose: testMessagePurpose,
		To:      recipient,
		Subject: testMessageSubject,
		Body:    sensitive.NewText(testMessageBody),
	})
	result := TestMessageResult{Accepted: true}
	if failed, ok := errors.AsType[*SendError](err); ok {
		result = TestMessageResult{Reason: failed.Reason}
	} else if errors.Is(err, ErrPasswordUnreadable) {
		// Settings that cannot be decrypted cannot send, so they have not passed.
		return TestMessageResult{}, errors.Join(err, s.storage.UpdateSystemEmailTestedAt(ctx, revision, nil))
	} else if err != nil {
		return TestMessageResult{}, err
	}

	// A pass sets the tested time and a failure clears it, even one where
	// only the recipient was refused. A save during the send changed the
	// revision, so the saved settings keep their own.
	var testedAt *time.Time
	if result.Accepted {
		now := s.now()
		testedAt = &now
	}
	if err := s.storage.UpdateSystemEmailTestedAt(ctx, revision, testedAt); err != nil {
		return TestMessageResult{}, err
	}
	return result, nil
}
