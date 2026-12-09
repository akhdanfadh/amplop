package mailjobs

import (
	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/connectedaccount"
)

// addConnectStateCleanup adds the cleanup of expired connect states with
// accounts, or nothing when accounts is nil. It returns DBOS's error saving
// its schedule.
func addConnectStateCleanup(w *dbosutil.Worker, accounts *connectedaccount.Service) error {
	if accounts == nil {
		return nil
	}
	// Daily: the row holds no address, and an expired state is refused
	// whether or not it is still there.
	return w.AddCleanup("connect-states", accounts.DeleteExpiredStates, dbosutil.Daily)
}
