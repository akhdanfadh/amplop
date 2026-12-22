package identityjobs

import (
	"amplop/internal/identity/session"
	"amplop/internal/infra/dbosutil"
)

// addSessionCleanup adds the cleanups of old sign-in attempts and of expired
// sessions and sign-in challenges with service, or nothing when service is
// nil. It returns DBOS's error saving a schedule.
func addSessionCleanup(w *dbosutil.Worker, service *session.Service) error {
	if service == nil {
		return nil
	}
	// Hourly: an attempt's row holds a typed email and an address prefix.
	if err := w.AddCleanup("sign-in-attempts", service.DeleteOldAttempts, dbosutil.Hourly); err != nil {
		return err
	}
	// Daily: the rows hold only their own member's data, and an expired
	// session or challenge is refused whether or not its row is still there.
	if err := w.AddCleanup("sessions", service.DeleteExpiredSessions, dbosutil.Daily); err != nil {
		return err
	}
	return w.AddCleanup("sign-in-challenges", service.DeleteExpiredChallenges, dbosutil.Daily)
}
