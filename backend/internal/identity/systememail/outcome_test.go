package systememail

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/emailaddress"
)

// Each way a send can end has its outcome; only failures a retry may fix
// return an error, and that error never quotes the server's reply, which
// DBOS keeps with the run.
func TestSendOutcome(t *testing.T) {
	notSent := errors.New("notice not sent")
	lost := errors.New("connection lost")
	reply := errors.New("535 authentication failed for password hunter2")
	cases := map[string]struct {
		err      error
		want     Outcome
		retry    error
		retryMsg string
	}{
		"an accepted send is sent":                        {want: OutcomeSent},
		"no settings skip the send":                       {err: ErrNotConfigured, want: OutcomeNotConfigured},
		"untested settings skip the send":                 {err: ErrNotTested, want: OutcomeNotTested},
		"an unreadable saved password fails for good":     {err: ErrPasswordUnreadable, want: OutcomeUnsendable},
		"an invalid address fails for good":               {err: emailaddress.ErrInvalid, want: OutcomeUnsendable},
		"a recipient refused for good is not tried again": {err: &SendError{Reason: ReasonRecipient, Err: lost, Permanent: true}, want: OutcomeRecipientRefused},
		"a recipient refused for now is tried again": {
			err: &SendError{Reason: ReasonRecipient, Err: lost}, retry: notSent,
			retryMsg: "notice not sent: failed at recipient",
		},
		"a sign-in refused for good is tried again": {
			err: &SendError{Reason: ReasonAuth, Err: reply, Permanent: true}, retry: notSent,
			retryMsg: "notice not sent: failed at auth",
		},
		"an unconfirmed send is tried again": {
			err: &SendError{Reason: ReasonTimeout, Err: reply, Unconfirmed: true}, retry: notSent,
			retryMsg: "notice not sent: failed at timeout, unconfirmed",
		},
		"unreadable settings are tried again with their own error": {err: lost, retry: lost, retryMsg: lost.Error()},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given an error a send returned.

			// When it is sorted.
			outcome, err := SendOutcome(c.err, notSent)

			// Then it is an outcome or an error to retry, never both.
			assert.Equal(t, c.want, outcome)
			require.ErrorIs(t, err, c.retry)
			if c.retry != nil {
				assert.EqualError(t, err, c.retryMsg)
			}
		})
	}
}
