package passwordreset

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	assert.Equal(t, deployguide.Words(clientLimit)+" from one client", deployguide.Limit(t, "problem=password-reset-throttled").AtMost)

	links := deployguide.Limit(t, `outcome="`+string(OutcomeOverLimits)+`"`)
	assert.Equal(t, "Password reset links, to one member", links.Limit)
	assert.Equal(t, deployguide.Words(linkBurstLimit, linkDailyLimit), links.AtMost)
}
