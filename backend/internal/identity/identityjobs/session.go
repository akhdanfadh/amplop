package identityjobs

import (
	"amplop/internal/identity/session"
	"amplop/internal/infra/dbosutil"
)

// addSessionCleanup adds the cleanups of expired sessions and sign-in
// challenges with service. It returns DBOS's error saving a schedule.
func addSessionCleanup(w *dbosutil.Worker, service *session.Service) error {
	// Daily: the rows hold only their own member's data, and an expired
	// session or challenge is refused whether or not its row is still there.
	if err := w.AddCleanup("sessions", service.DeleteExpiredSessions, dbosutil.Daily); err != nil {
		return err
	}
	return w.AddCleanup("sign-in-challenges", service.DeleteExpiredChallenges, dbosutil.Daily)
}
