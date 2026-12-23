package identityjobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/infra/dbosutil"
)

// The send is retried 3 more times, waiting 1, 2, then 2 minutes; the docs
// promise it.
func TestPasswordResetLinkRetryPolicy(t *testing.T) {
	assert.Equal(t, dbosutil.Retries{Attempts: 3, Base: time.Minute, Ceiling: 2 * time.Minute}, DefaultWaits().LinkRetries)
}
