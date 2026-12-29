package identityjobs

import (
	"context"

	"amplop/internal/infra/dbosutil"
)

// CancelRestoredRuns cancels, through jobs, the reset links that waited to
// be sent when a restored database was backed up: the person asked for one
// then, and a link that comes days later only alarms them. The two notices go
// out: each says when the change it tells of was made, which is still true,
// and a second copy costs less than none.
func CancelRestoredRuns(_ context.Context, jobs *dbosutil.Client) error {
	return jobs.CancelUnfinished(passwordResetLinkWorkflow)
}
