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
// amplop uses it: no reset link that waited at the backup is sent, and
// amplop is under maintenance until an administrator or the host operator
// ends it.
func RestoreSteps() postgres.RestoreSteps {
	return dbosutil.RestoreSteps(identityjobs.CancelRestoredRuns,
		func(ctx context.Context, tx pgx.Tx, _ *dbosutil.Client, _ postgres.Restore) error {
			return identitystore.StartMaintenanceAfterRestore(ctx, tx)
		})
}
