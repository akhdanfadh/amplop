package identityjobs

import (
	"amplop/internal/identity/registration"
	"amplop/internal/infra/dbosutil"
)

// addRegistrationCleanup adds the cleanups of expired registration links
// and old registration attempts with service, or nothing when service is
// nil. It returns DBOS's error saving a schedule.
func addRegistrationCleanup(w *dbosutil.Worker, service *registration.Service) error {
	if service == nil {
		return nil
	}
	// Hourly: a link's row may hold the address of someone who is not a
	// member.
	if err := w.AddCleanup("registration-links", service.DeleteExpiredLinks, dbosutil.Hourly); err != nil {
		return err
	}
	// Hourly: an attempt's row holds a visitor's email and address prefix.
	return w.AddCleanup("registration-attempts", service.DeleteOldAttempts, dbosutil.Hourly)
}
