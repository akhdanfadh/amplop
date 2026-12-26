package totp

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	assert.Equal(t, deployguide.Words(shortLimit, longLimit)+" for one member", deployguide.Limit(t, "problem=totp-throttled").AtMost)
}
