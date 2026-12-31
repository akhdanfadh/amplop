package systememail

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	assert.Equal(t, deployguide.Words(testMessageLimits...)+" by all administrators together", deployguide.Limit(t, "problem=test-message-throttled").AtMost)
}
