package systememail

import (
	"context"
	"errors"
	"time"
	"uuid"

	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// The limits on test messages, for all administrators together, amplop's own
// choice. Each is sent through the operator's one mail account, whose provider
// allows only so many a day, e.g. 100 on Resend's free plan
// (https://resend.com/docs/knowledge-base/account-quotas-and-limits), and
// amplop's other mail must still fit beside them. The short window leaves room
// for one save and test a minute, as fast as a person goes, and stops a script
// within seconds. One administrator can use the limits up for the others,
// which is accepted because amplop clear-limits clears them, and a save needs
// no test to take effect, though open registration stays paused until one
// passes.
var (
	shortTestMessageLimit = attemptlimit.Limit{Window: 15 * time.Minute, Max: 15}
	longTestMessageLimit  = attemptlimit.Limit{Window: 24 * time.Hour, Max: 30}

	// testMessageLimits are both: what judges a test message also says how
	// long it counts, so no limit can miss one that expired too early.
	testMessageLimits = []attemptlimit.Limit{shortTestMessageLimit, longTestMessageLimit}
)

// TestMessageLimits returns the limits on test messages: the short window and the long one.
func TestMessageLimits() (attemptlimit.Limit, attemptlimit.Limit) {
	return shortTestMessageLimit, longTestMessageLimit
}

// ErrTestMessageThrottled means the administrators sent too many test messages recently.
var ErrTestMessageThrottled = errors.New("system email test messages throttled")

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

// SendTestMessage sends a test message to recipient with the saved settings,
// for the administrator with actorID, and records whether they passed. It
// returns four errors without changing the tested time:
// [emailaddress.ErrInvalid] for an invalid recipient, [ErrSessionEnded] when
// the session with sessionID, which the request was checked with, has ended,
// an [*attemptlimit.Error] that holds [ErrTestMessageThrottled] and the wait
// when too many test messages were sent, and [ErrNotConfigured] when nothing
// is saved. It returns [ErrPasswordUnreadable], after clearing the tested time
// of the settings it read, when the password cannot be decrypted. It returns
// other errors when the message cannot be counted, the settings cannot be
// read, the send fails for a reason other than the server or network, or the
// result cannot be recorded.
func (s *Service) SendTestMessage(ctx context.Context, actorID memberid.ID, sessionID uuid.UUID, recipient string) (TestMessageResult, error) {
	// 1. Refuse an invalid recipient before counting: nothing would be sent.
	to, err := emailaddress.Parse(recipient)
	if err != nil {
		return TestMessageResult{}, err
	}

	// 2. Count the message before it is sent, so that messages sent at once
	// can't pass the limits together, and a failed one counts too. So does one
	// with no settings saved: checking for them first would read them twice.
	err = s.storage.ReserveTestMessage(ctx, actorID, sessionID, s.now(), func(earlier []time.Time) (attemptlimit.Span, error) {
		// Read under the lock, so a request that waited counts from now.
		now := s.now()
		if wait := attemptlimit.Wait(earlier, now, testMessageLimits...); wait > 0 {
			return attemptlimit.Span{}, &attemptlimit.Error{Err: ErrTestMessageThrottled, Wait: wait}
		}
		return attemptlimit.NewSpan(now, testMessageLimits...), nil
	})
	if err != nil {
		return TestMessageResult{}, err
	}

	revision, err := s.Send(ctx, Outgoing{
		Purpose: testMessagePurpose,
		To:      to,
		Subject: testMessageSubject,
		Body:    sensitive.NewText(testMessageBody),
	})
	result := TestMessageResult{Accepted: true}
	if failed, ok := errors.AsType[*SendError](err); ok {
		result = TestMessageResult{Reason: failed.Reason}
	} else if err != nil {
		return TestMessageResult{}, err
	}

	// A pass sets the tested time and a failure clears it, even one where
	// only the recipient was refused. Settings saved during the send keep
	// their own tested time, as the query says.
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
