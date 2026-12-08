package identityjobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/infra/dbosutil"
)

// quick returns policy with its waits shortened to a millisecond, keeping
// how many retries it has.
func quick(policy dbosutil.Retries) dbosutil.Retries {
	policy.Base, policy.Ceiling = time.Millisecond, time.Millisecond
	return policy
}

// Notices are retried 5 more times, waiting 1, 2, 4, 8, then 15 minutes;
// the docs promise it for the recovery notice and the password changed
// notice.
func TestNoticeRetryPolicy(t *testing.T) {
	assert.Equal(t, dbosutil.Retries{Attempts: 5, Base: time.Minute, Ceiling: 15 * time.Minute}, DefaultWaits().NoticeRetries)
}
