package identityjobs

import (
	"amplop/internal/identity/passwordreset"
	"amplop/internal/infra/dbosutil"
)

// addPasswordResetCleanup adds the cleanup of expired reset links with
// service. It returns DBOS's error saving the schedule.
func addPasswordResetCleanup(w *dbosutil.Worker, service *passwordreset.Service) error {
	// Daily: like email verification links, the row holds the member's own
	// address, and redeeming refuses an expired link whether or not it is
	// still there.
	return w.AddCleanup("password-reset-links", service.DeleteExpiredLinks, dbosutil.Daily)
}
