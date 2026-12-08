package identityjobs

import "amplop/internal/infra/dbosutil"

// addResetAttemptCleanup adds the cleanup of old reset attempts
// with rows, or nothing when rows is nil. It returns DBOS's error saving
// its schedule.
func addResetAttemptCleanup(w *dbosutil.Worker, rows expired) error {
	if rows == nil {
		return nil
	}
	// Hourly: the row holds the address prefix of whoever asked, who may
	// not be a member.
	return w.AddCleanup("password-reset-attempts", rows.DeleteExpired, dbosutil.Hourly)
}

// addResetLinkCleanup adds the cleanup of expired reset links
// with rows, or nothing when rows is nil. It returns DBOS's error saving
// its schedule.
func addResetLinkCleanup(w *dbosutil.Worker, rows expired) error {
	if rows == nil {
		return nil
	}
	// Daily: like email verification links, the row holds the member's
	// own address, and redeeming refuses an expired link whether or not it
	// is still there.
	return w.AddCleanup("password-reset-links", rows.DeleteExpired, dbosutil.Daily)
}
