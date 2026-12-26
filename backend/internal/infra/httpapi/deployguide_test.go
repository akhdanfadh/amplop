package httpapi

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	assert.Equal(t, fmt.Sprintf("%d at once, then %v a second, from one client for each action, e.g. signing in", requestBurst, requestRate), deployguide.Limit(t, "problem=too-many-requests").AtMost)
}
