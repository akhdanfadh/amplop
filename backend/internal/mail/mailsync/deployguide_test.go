package mailsync

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	assert.Equal(t, deployguide.Words(requestLimit)+" for one connected account", deployguide.Limit(t, "problem=sync-throttled").AtMost)
}
