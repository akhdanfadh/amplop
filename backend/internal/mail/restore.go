package mail

import (
	"context"

	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/mail/mailstore"
)

// RestoreSteps returns what mail does to a restored database before amplop
// uses it: no message that waited at the backup is sent. It cancels no send
// job, for the reason outgoingmessage's README gives.
func RestoreSteps() postgres.RestoreSteps {
	return dbosutil.RestoreSteps(nil,
		func(ctx context.Context, tx pgx.Tx, _ *dbosutil.Client, _ postgres.Restore) error {
			return mailstore.EndRestoredSends(ctx, tx)
		})
}
