package identityjobs

import (
	"amplop/internal/identity/session"
	"amplop/internal/infra/dbosutil"
)

// addSessionCleanup adds the cleanup of old sign-in attempts with service,
// or nothing when service is nil. It returns DBOS's error saving a
// schedule.
func addSessionCleanup(w *dbosutil.Worker, service *session.Service) error {
	if service == nil {
		return nil
	}
	// Hourly: an attempt's row holds a typed email and an address prefix.
	return w.AddCleanup("sign-in-attempts", service.DeleteOldAttempts, dbosutil.Hourly)
}
