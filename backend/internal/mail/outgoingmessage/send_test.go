package outgoingmessage

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Each of Gmail's answers to a send is sorted by what it says of the
// message: one that says nothing leaves it sending for the check.
func TestAfterSend(t *testing.T) {
	tests := []struct {
		name     string
		err      error
		status   Status
		failure  Failure
		answered bool
	}{
		{"sent", nil, StatusSent, "", true},
		{"refused", fmt.Errorf("%w: 400", ErrRefused), StatusFailed, FailureRefused, true},
		{"sending limit", fmt.Errorf("%w: 429", ErrSendingLimit), StatusFailed, FailureSendingLimit, true},
		{"not sent", fmt.Errorf("%w: no connection", ErrNotSent), StatusWaiting, "", true},
		{"unanswered", fmt.Errorf("%w: timeout", ErrUnanswered), StatusSending, "", false},
		{"any other", errors.New("connection reset"), StatusSending, "", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			status, failure, answered := afterSend(test.err)

			assert.Equal(t, test.status, status)
			assert.Equal(t, test.failure, failure)
			assert.Equal(t, test.answered, answered)
		})
	}
}

// A check ends the message sent when Gmail has it, and unknown when it
// found nothing or could not tell; any other error may pass.
func TestAfterCheck(t *testing.T) {
	tests := []struct {
		name   string
		err    error
		status Status
		ended  bool
	}{
		{"found", nil, StatusSent, true},
		{"not found", ErrSentNotFound, StatusUnknown, true},
		{"incomplete", fmt.Errorf("%w: history expired", ErrCheckIncomplete), StatusUnknown, true},
		{"failed", errors.New("google unavailable"), "", false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			status, ended := afterCheck(test.err)

			assert.Equal(t, test.status, status)
			assert.Equal(t, test.ended, ended)
		})
	}
}

// Giving up fails a waiting message, which was not sent, and leaves a
// sending one unknown, as it may have been.
func TestGivenUp(t *testing.T) {
	tests := []struct {
		from    Status
		status  Status
		failure Failure
	}{
		{StatusWaiting, StatusFailed, FailureGaveUp},
		{StatusSending, StatusUnknown, ""},
	}
	for _, test := range tests {
		t.Run(string(test.from), func(t *testing.T) {
			status, failure := givenUp(test.from)

			assert.Equal(t, test.status, status)
			assert.Equal(t, test.failure, failure)
		})
	}
}
