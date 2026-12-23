package identityjobs

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/infra/dbosutil"
)

// Notices are retried 5 more times, waiting 1, 2, 4, 8, then 15 minutes;
// the docs promise it for the password changed notice.
func TestNoticeRetryPolicy(t *testing.T) {
	assert.Equal(t, dbosutil.Retries{Attempts: 5, Base: time.Minute, Ceiling: 15 * time.Minute}, DefaultWaits().NoticeRetries)
}
