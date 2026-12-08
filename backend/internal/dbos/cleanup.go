package dbos

import (
	"context"

	"amplop/internal/infra/dbosutil"
)

// expired deletes one bounded batch of a feature's expired rows, e.g.
// emailverification.Cleanup.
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
		// Hourly: the row holds the address of someone who is not a
		// member.
		{"registration-links", s.RegistrationCleanup, dbosutil.Hourly},
		// Hourly: the row holds the address prefix of whoever asked, who
		// may not be a member.
		{"password-reset-attempts", s.PasswordResetAttemptCleanup, dbosutil.Hourly},
		// Daily: the row holds the member's own address, and redeeming
		// refuses an expired link whether or not it is still there.
		{"email-verification-links", s.EmailVerificationCleanup, dbosutil.Daily},
		{"password-reset-links", s.PasswordResetCleanup, dbosutil.Daily},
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
