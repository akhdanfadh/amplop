package passwordreset

import "amplop/internal/identity/systememail"

// Outcome is how a password reset email job ended without an error worth
// retrying.
type Outcome string

// How a password reset email job can end: sent, skipped, or failed for
// good.
const (
	OutcomeSent                     = Outcome(systememail.OutcomeSent)
	OutcomeNoAccount        Outcome = "skipped: no account has the email"
	OutcomeUnverified       Outcome = "skipped: the account's email is not verified"
	OutcomeOverLimits       Outcome = "skipped: the account is over its limits"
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
// it, having no one who may get it, or holding a link that no longer works.
func (o Outcome) Failed() bool {
	switch o {
	case OutcomeSent, OutcomeNoAccount, OutcomeNoRecipient, OutcomeUnverified, OutcomeOverLimits, OutcomeLinkInvalid:
		return false
	}
	return true
}
