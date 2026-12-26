package registration

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	everyone := deployguide.Limit(t, "problem=registration-throttled")
	assert.Equal(t, "Registration emails, to everyone together", everyone.Limit)
	assert.Equal(t, deployguide.Words(instanceLimit), everyone.AtMost)

	address := deployguide.Limit(t, `outcome="`+skippedLogText+`"`)
	assert.Equal(t, "Registration emails, to one address", address.Limit)
	assert.Equal(t, deployguide.Words(emailShortLimit, emailLongLimit), address.AtMost)
}
