package identityjobs

import "amplop/internal/infra/dbosutil"

// addEmailVerificationCleanup adds the cleanup of expired email
// verification links with rows, or nothing when rows is nil. It returns
// DBOS's error saving its schedule.
func addEmailVerificationCleanup(w *dbosutil.Worker, rows expired) error {
	if rows == nil {
		return nil
	}
	// Daily: the row holds the member's own address, and redeeming refuses
	// an expired link whether or not it is still there.
	return w.AddCleanup("email-verification-links", rows.DeleteExpired, dbosutil.Daily)
}
