package identityjobs

import (
	"amplop/internal/identity/emailverification"
	"amplop/internal/infra/dbosutil"
)

// addEmailVerificationCleanup adds the cleanup of expired email
// verification links with service, or nothing when service is nil. It
// returns DBOS's error saving its schedule.
func addEmailVerificationCleanup(w *dbosutil.Worker, service *emailverification.Service) error {
	if service == nil {
		return nil
	}
	// Daily: the row holds the member's own address, and redeeming refuses
	// an expired link whether or not it is still there.
	return w.AddCleanup("email-verification-links", service.DeleteExpiredLinks, dbosutil.Daily)
}
