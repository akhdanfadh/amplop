package apitests

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/server/servertest"
)

// A copy that answers the API warns at its start when setup is done and
// its token is still set, so the operator removes a secret that no longer
// does anything, and says nothing while setup is still open or once the
// token is removed.
func TestSetupTokenLeftSet(t *testing.T) {
	t.Parallel()
	const warning = "setup is complete; remove AMPLOP_SETUP_TOKEN"
	withToken := servertest.CopyOptions{Settings: map[string]string{"AMPLOP_SETUP_TOKEN": "a-setup-token-of-at-least-32-characters"}}

	// Given one deployment whose first administrator exists, and one with
	// no account yet.
	done := servertest.NewDeployment(t, servertest.Options{})
	open := servertest.NewDeployment(t, servertest.Options{Empty: true})

	// When an API copy starts on each with a setup token, and on the first
	// again without one.
	afterSetup := done.StartCopy(t, withToken)
	beforeSetup := open.StartCopy(t, withToken)
	tokenRemoved := done.StartCopy(t, servertest.CopyOptions{})

	// Then only the one whose setup is done and token still set warns.
	assert.Contains(t, afterSetup.Logs(), warning)
	assert.NotContains(t, beforeSetup.Logs(), warning)
	assert.NotContains(t, tokenRemoved.Logs(), warning)
}
