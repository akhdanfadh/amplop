package postgres

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"

	"amplop/internal/infra/postgres/sqlc"
)

// InsertAuditEvent records action at occurredAt in tx, done by actorID to
// targetID; nil is none, and the table takes both as nil only for the events
// limits-cleared, which package attemptstore records, system-email-removed,
// which identitystore's UpdateRecovery records, database-restored, which
// [Migrate] records, and maintenance-started, maintenance-ended, and
// member-passwords-expired, which identitystore's UpdateMaintenance records for
// the host operator. The time is the feature's, so the row counts by the clock
// amplop counts by, not the database's. It takes a transaction, so the event
// commits or rolls back with the change it records.
func InsertAuditEvent(ctx context.Context, tx pgx.Tx, occurredAt time.Time, action string, actorID, targetID *int64) error {
	return sqlc.New(tx).InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{
		OccurredAt: occurredAt, Action: action, ActorUserID: actorID, TargetUserID: targetID,
	})
}
