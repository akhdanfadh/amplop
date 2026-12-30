package systememail

import (
	"errors"
	"fmt"

	"amplop/internal/util/emailaddress"
)

// Outcome is how a send ended for a job that retries, in the text the job
// saves with its run and logs. It names no address.
type Outcome string

// How a send can end without another try.
const (
	OutcomeSent             Outcome = "sent"
	OutcomeNotConfigured    Outcome = "skipped: system email is not configured"
	OutcomeNotTested        Outcome = "skipped: system email has not passed a test"
	OutcomeNoRecipient      Outcome = "skipped: the account is missing or deactivated"
	OutcomeUnsendable       Outcome = "failed: the address or the saved password is unusable"
	OutcomeRecipientRefused Outcome = "failed: the mail server refused the address for good"
	OutcomeSignInFailed     Outcome = "failed: could not sign in to the mail server"
	OutcomeSendRefused      Outcome = "failed: the mail server refused the send for good"
)

// Failed reports whether o means a notice could not reach someone who should
// have had it, e.g. because system email is not configured, as opposed to
// sending it, or having no one who may get it.
func (o Outcome) Failed() bool {
	return o != OutcomeSent && o != OutcomeNoRecipient
}

// SendOutcome returns what err, from a send with system email settings or from
// [CheckSettings], means for a job that retries: [OutcomeSent] for nil, the
// outcome of a failure no retry can fix (settings missing or untested, an
// address or a saved password that cannot work, a recipient the server refused
// with a 5xx reply), an error wrapping notSent for any other [*SendError], an
// unconfirmed one included, and any other error unchanged. The error
// wrapping notSent names the failed step and never the server's reply.
func SendOutcome(err, notSent error) (Outcome, error) {
	switch {
	case err == nil:
		return OutcomeSent, nil
	case errors.Is(err, ErrNotConfigured):
		return OutcomeNotConfigured, nil
	case errors.Is(err, ErrNotTested):
		return OutcomeNotTested, nil
	case errors.Is(err, ErrPasswordUnreadable), errors.Is(err, emailaddress.ErrInvalid):
		return OutcomeUnsendable, nil
	}

	failed, isSendError := errors.AsType[*SendError](err)
	if !isSendError {
		return "", err
	}
	// A recipient refused with a 5xx reply would only be refused again.
	// Any other refusal may pass once an administrator fixes the saved settings;
	// [SendOutcomeEndingAtRefusal] is for a job that should not repeat a
	// refused send.
	if failed.Reason == ReasonRecipient && failed.Permanent {
		return OutcomeRecipientRefused, nil
	}

	// An unconfirmed send is retried too: a second copy costs less than none.
	//
	// The job logs this error and DBOS keeps it with the run, readable in its
	// tables, and the server's reply can quote what amplop sent it, e.g. a
	// live reset link or the SMTP password; the send has logged where it
	// failed.
	state := ""
	if failed.Unconfirmed {
		state = ", unconfirmed"
	}
	return "", fmt.Errorf("%w: failed at %s%s", notSent, failed.Reason, state)
}

// SendOutcomeEndingAtRefusal is [SendOutcome] for a job that should not repeat
// a refused send, e.g. one that sends with settings nobody can fix: it also
// returns [OutcomeSignInFailed] for a sign-in that failed, and
// [OutcomeSendRefused] for any other refusal for good.
func SendOutcomeEndingAtRefusal(err, notSent error) (Outcome, error) {
	if failed, ok := errors.AsType[*SendError](err); ok {
		switch {
		// Providers lock an account after repeated refused sign-ins, and answer
		// a throttled sign-in with a 4xx, so the reply's code does not decide
		// here. A server that refuses with a 4xx and then goes silent reads as a
		// timeout, which is still retried
		// (https://github.com/akhdanfadh/amplop/issues/182).
		case failed.Reason == ReasonAuth:
			return OutcomeSignInFailed, nil
		// A refusal for good gets the same answer again (RFC 5321, section
		// 4.2.1). The recipient's is [SendOutcome]'s.
		case failed.Permanent && failed.Reason != ReasonRecipient:
			return OutcomeSendRefused, nil
		}
	}
	return SendOutcome(err, notSent)
}
