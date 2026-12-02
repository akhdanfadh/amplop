package postgres

import (
	"context"
	"time"

	"amplop/internal/repository/postgres/sqlc"
)

// insertAuditEvent records action at occurredAt through queries, done by
// actorID to targetID; nil is none, and one of them must be set. The time
// is the feature's, so the row counts by the clock amplop counts by, not
// the database's.
func insertAuditEvent(ctx context.Context, queries *sqlc.Queries, occurredAt time.Time, action string, actorID, targetID *int64) error {
	return queries.InsertAuditEvent(ctx, sqlc.InsertAuditEventParams{
		OccurredAt: occurredAt, Action: action, ActorUserID: actorID, TargetUserID: targetID,
	})
}
