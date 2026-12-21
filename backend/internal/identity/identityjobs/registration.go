package identityjobs

import (
	"amplop/internal/identity/registration"
	"amplop/internal/infra/dbosutil"
)

// addRegistrationCleanup adds the cleanup of expired registration links
// with service, or nothing when service is nil. It returns DBOS's error
// saving its schedule.
func addRegistrationCleanup(w *dbosutil.Worker, service *registration.Service) error {
	if service == nil {
		return nil
	}
	// Hourly: a link's row may hold the address of someone who is not a
	// member.
	return w.AddCleanup("registration-links", service.DeleteExpiredLinks, dbosutil.Hourly)
}
