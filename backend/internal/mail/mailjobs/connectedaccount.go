package mailjobs

import "amplop/internal/infra/dbosutil"

// addConnectStateCleanup adds the cleanup of expired connect states with
// rows, or nothing when rows is nil. It returns DBOS's error saving its
// schedule.
func addConnectStateCleanup(w *dbosutil.Worker, rows expired) error {
	if rows == nil {
		return nil
	}
	// Daily: the row holds no address, and an expired state is refused
	// whether or not it is still there.
	return w.AddCleanup("connect-states", rows.DeleteExpired, dbosutil.Daily)
}
