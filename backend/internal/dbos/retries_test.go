package dbos

import (
	"time"

	"amplop/internal/infra/dbosutil"
)

// quick returns policy with its waits shortened to a millisecond, keeping
// how many retries it has.
func quick(policy dbosutil.Retries) dbosutil.Retries {
	policy.Base, policy.Ceiling = time.Millisecond, time.Millisecond
	return policy
}
