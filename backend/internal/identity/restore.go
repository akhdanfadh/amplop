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
// amplop uses it: no reset link that waited at the backup is sent, the password
// of an administrator without two-factor authentication no longer signs in,
// amplop is under maintenance until an administrator or the host operator ends
// it, and every account has a notice of the restore.
func RestoreSteps() postgres.RestoreSteps {
	return dbosutil.RestoreSteps(identityjobs.CancelRestoredRuns,
		func(ctx context.Context, tx pgx.Tx, _ *dbosutil.Client, restore postgres.Restore) error {
			if err := identitystore.ExpireAdminUserPasswordsWithoutTOTP(ctx, tx, restore.RestoredAt); err != nil {
				return err
			}
			if err := identitystore.StartMaintenanceAfterRestore(ctx, tx); err != nil {
				return err
			}
			return identitystore.SaveRestoreNotices(ctx, tx)
		})
}
