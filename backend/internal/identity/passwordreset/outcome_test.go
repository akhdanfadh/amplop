package passwordreset

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// An outcome failed when the job could not send what it should have; a
// sent email, no one to send to, or a link that no longer works, is not a
// failure.
func TestOutcomeFailed(t *testing.T) {
	for outcome, failed := range map[Outcome]bool{
		OutcomeSent:             false,
		OutcomeNoAccount:        false,
		OutcomeUnverified:       false,
		OutcomeOverLimits:       false,
		OutcomeLinkInvalid:      false,
		OutcomeNoRecipient:      false,
		OutcomeNotConfigured:    true,
		OutcomeUnsendable:       true,
		OutcomeRecipientRefused: true,
		OutcomeSignInFailed:     true,
		OutcomeSendRefused:      true,
	} {
		assert.Equal(t, failed, outcome.Failed(), string(outcome))
	}
}
