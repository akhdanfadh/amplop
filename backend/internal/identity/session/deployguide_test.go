package session

import (
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/testkit/deployguide"
)

// The operator's guide states the limits this package has.
func TestDeployGuide(t *testing.T) {
	assert.Equal(t, deployguide.Words(pairLimit)+" for one email address from one client, "+deployguide.Words(clientLimit)+" from one client", deployguide.Limit(t, "problem=sign-in-throttled").AtMost)
	assert.Equal(t, fmt.Sprintf("%d for one member", MaxSessions), deployguide.Limit(t, `msg="`+capReachedMessage+`"`).AtMost)
}
