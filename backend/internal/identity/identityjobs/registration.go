package identityjobs

import "amplop/internal/infra/dbosutil"

// addRegistrationCleanup adds the cleanup of expired registration links
// with rows, or nothing when rows is nil. It returns DBOS's error saving
// its schedule.
func addRegistrationCleanup(w *dbosutil.Worker, rows expired) error {
	if rows == nil {
		return nil
	}
	// Hourly: the row holds the address of someone who is not a member.
	return w.AddCleanup("registration-links", rows.DeleteExpired, dbosutil.Hourly)
}
