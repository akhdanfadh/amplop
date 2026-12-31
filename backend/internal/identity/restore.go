package identity

import (
	"context"

	"github.com/jackc/pgx/v5"

	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/identitystore"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
)

// RestoreSteps returns what identity does to a restored database before
// amplop uses it: no reset link, and no email about an earlier restore, that
// waited at the backup is sent, the password of an administrator without
// two-factor authentication no longer signs in, amplop is under maintenance
// until an administrator or the host operator ends it, every account has a
// notice of the restore, and, if system email has passed a test, each active
// administrator is emailed.
func RestoreSteps() postgres.RestoreSteps {
	return dbosutil.RestoreSteps(identityjobs.CancelRestoredRuns,
		func(ctx context.Context, tx pgx.Tx, jobs *dbosutil.Client, restore postgres.Restore) error {
			if err := identitystore.ExpireAdminUserPasswordsWithoutTOTP(ctx, tx, restore.RestoredAt); err != nil {
				return err
			}

			// 1. Start maintenance before the emails: who gets one depends on its
			// reason.
			if err := identitystore.StartMaintenanceAfterRestore(ctx, tx); err != nil {
				return err
			}

			// 2. Save the notices and the emails.
			return identitystore.SaveRestoreNotices(ctx, tx, identityjobs.NewClient(jobs))
		})
}
