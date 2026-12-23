package passwordreset

import "amplop/internal/identity/systememail"

// Outcome is how a password reset email job ended without an error worth
// retrying.
type Outcome string

// How a password reset email job can end: sent, skipped, or failed for
// good.
const (
	OutcomeSent                     = Outcome(systememail.OutcomeSent)
	OutcomeNotEligible      Outcome = "skipped: no account, or one that may not reset or is over its limits"
	OutcomeLinkInvalid      Outcome = "skipped: the link stopped working before the next try"
	OutcomeNoRecipient      Outcome = "skipped: the user is gone or deactivated"
	OutcomeNotConfigured            = Outcome(systememail.OutcomeNotConfigured)
	OutcomeUnsendable               = Outcome(systememail.OutcomeUnsendable)
	OutcomeRecipientRefused         = Outcome(systememail.OutcomeRecipientRefused)
	OutcomeSignInFailed     Outcome = "failed: could not sign in to the mail server"
	OutcomeSendRefused      Outcome = "failed: the mail server refused the send for good"
)

// Failed reports whether o means the job could not send what it should
// have, e.g. because system email is not configured, as opposed to sending
// it, having no one to send to, or holding a link that no longer works.
func (o Outcome) Failed() bool {
	return o != OutcomeSent && o != OutcomeNotEligible && o != OutcomeLinkInvalid && o != OutcomeNoRecipient
}
