package mailjobs

import "amplop/internal/infra/dbosutil"

// addUnusedContentCleanup adds the cleanup of message content no message
// uses with rows, or nothing when rows is nil. It returns DBOS's error
// saving its schedule.
func addUnusedContentCleanup(w *dbosutil.Worker, rows expired) error {
	if rows == nil {
		return nil
	}
	// Daily: each run lists the whole content store. searchRebuildCron
	// keeps the nightly rebuild off its hour.
	return w.AddCleanup("unused-message-content", rows.DeleteExpired, dbosutil.Daily)
}
