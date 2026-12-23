package identityjobs

import (
	"amplop/internal/identity/passwordreset"
	"amplop/internal/infra/dbosutil"
)

// addPasswordResetCleanup adds the cleanups of old reset attempts and of
// expired reset links with service, or nothing when service is nil. It
// returns DBOS's error saving a schedule.
func addPasswordResetCleanup(w *dbosutil.Worker, service *passwordreset.Service) error {
	if service == nil {
		return nil
	}
	// Hourly: the row holds the address prefix of whoever asked, who may
	// not be a member.
	if err := w.AddCleanup("password-reset-attempts", service.DeleteOldAttempts, dbosutil.Hourly); err != nil {
		return err
	}
	// Daily: like email verification links, the row holds the member's own
	// address, and redeeming refuses an expired link whether or not it is
	// still there.
	return w.AddCleanup("password-reset-links", service.DeleteExpiredLinks, dbosutil.Daily)
}
