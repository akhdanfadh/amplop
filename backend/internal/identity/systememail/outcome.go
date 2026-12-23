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
	OutcomeUnsendable       Outcome = "failed: the address or the saved password is unusable"
	OutcomeRecipientRefused Outcome = "failed: the mail server refused the address for good"
)

// SendOutcome returns what err, from [Service.Send] or [CheckSettings],
// means for a job that retries: [OutcomeSent] for nil, the outcome of a
// failure no retry can fix (settings missing or untested, an address or a
// saved password that cannot work, a recipient the server refused with a
// 5xx reply), an error wrapping notSent for any other [*SendError], an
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
	// Any other refusal may pass once an administrator fixes the settings.
	if failed.Reason == ReasonRecipient && failed.Permanent {
		return OutcomeRecipientRefused, nil
	}

	// An unconfirmed send is retried too: a second copy costs less than none.
	//
	// The job logs this error and DBOS keeps it with the run, readable in its
	// tables, and the server's reply can quote what amplop sent it, e.g. a
	// live reset link or the SMTP password; [Service.Send] has logged where
	// the send failed.
	state := ""
	if failed.Unconfirmed {
		state = ", unconfirmed"
	}
	return "", fmt.Errorf("%w: failed at %s%s", notSent, failed.Reason, state)
}
