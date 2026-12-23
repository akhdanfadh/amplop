package identityjobs

import (
	"amplop/internal/identity/totp"
	"amplop/internal/infra/dbosutil"
)

// addTOTPCleanup adds the cleanup of backup codes that stopped waiting
// with service, or nothing when service is nil. It returns DBOS's error
// saving the schedule.
func addTOTPCleanup(w *dbosutil.Worker, service *totp.Service) error {
	if service == nil {
		return nil
	}
	// Daily: the rows hold only their own member's data, and a set past its
	// time is refused whether or not its row is still there.
	return w.AddCleanup("waiting-backup-codes", service.DeleteExpiredWaitingCodes, dbosutil.Daily)
}
