package mailapi

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	assert.Equal(t, fmt.Sprintf("%d at once by one member", maxRunningSearches), deployguide.Limit(t, "problem=searches-running").AtMost)
}
