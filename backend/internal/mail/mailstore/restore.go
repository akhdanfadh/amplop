package mailstore

import (
	"context"

	"github.com/jackc/pgx/v5"

	"amplop/internal/mail/mailstore/sqlc"
)

// EndRestoredSends marks, in tx, every outgoing message of a restored
// database that waits as unknown, for the reason outgoingmessage's README
// gives.
func EndRestoredSends(ctx context.Context, tx pgx.Tx) error {
	return sqlc.New(tx).EndRestoredSends(ctx)
}
