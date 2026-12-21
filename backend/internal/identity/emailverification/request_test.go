package emailverification

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The cleanup deletes only expired links, so a link must live at least as
// long as the longest limit counts it.
func TestLinkLifetimeCoversThrottle(t *testing.T) {
	assert.GreaterOrEqual(t, LinkLifetime, longLimit.Window)
}
