package dbos

import (
	"context"

	"amplop/internal/infra/dbosutil"
)

// expired deletes one bounded batch of a feature's expired rows, e.g.
// connectedaccount.StateCleanup.
type expired interface {
	// DeleteExpired returns how many rows it deleted and whether more may
	// remain.
	DeleteExpired(ctx context.Context) (int, bool, error)
}

// addCleanups adds to w the cleanups of s that are set, and returns DBOS's
// error saving their schedules.
func addCleanups(w *dbosutil.Worker, s Services) error {
	features := []struct {
		name  string
		rows  expired
		every dbosutil.Interval
	}{
		// Daily: the row holds no address, and an expired state is refused
		// whether or not it is still there.
		{"connect-states", s.ConnectStateCleanup, dbosutil.Daily},
		// Daily: each run lists the whole content store. searchRebuildCron
		// keeps the nightly rebuild off its hour.
		{"unused-message-content", s.MessageContentCleanup, dbosutil.Daily},
	}
	for _, f := range features {
		if f.rows == nil {
			continue
		}
		if err := w.AddCleanup(f.name, f.rows.DeleteExpired, f.every); err != nil {
			return err
		}
	}
	return nil
}
