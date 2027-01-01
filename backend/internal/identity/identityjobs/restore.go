package identityjobs

import (
	"context"

	"amplop/internal/infra/dbosutil"
)

// CancelRestoredRuns cancels, through jobs, two kinds of email that waited to
// be sent when a restored database was backed up. A reset link: the person asked
// for one then, and a link that comes days later only alarms them. The email
// about an earlier restore: this restore saves its own, and the member would get
// two. The recovery, password changed, and system email change notices go out:
// each says when the change it tells of was made, which is still true, and a
// second copy costs less than none.
func CancelRestoredRuns(_ context.Context, jobs *dbosutil.Client) error {
	return jobs.CancelUnfinished(passwordResetLinkWorkflow, restoreNoticeWorkflow)
}
