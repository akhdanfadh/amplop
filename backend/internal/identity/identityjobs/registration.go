package identityjobs

import (
	"amplop/internal/identity/registration"
	"amplop/internal/infra/dbosutil"
)

// addRegistrationCleanup adds the cleanup of expired registration links
// with service. It returns DBOS's error saving the schedule.
func addRegistrationCleanup(w *dbosutil.Worker, service *registration.Service) error {
	// Hourly: a link's row may hold the address of someone who is not a
	// member.
	return w.AddCleanup("registration-links", service.DeleteExpiredLinks, dbosutil.Hourly)
}
