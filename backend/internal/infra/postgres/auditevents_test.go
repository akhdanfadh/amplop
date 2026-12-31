package postgres

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// auditEventUser adds the account audit events refer to in a test.
func auditEventUser(t *testing.T, conn *pgx.Conn) int64 {
	t.Helper()

	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now()) RETURNING id").Scan(&id))
	return id
}

// auditEvent is one audit_events row without its time.
type auditEvent struct {
	Action string
	Actor  *int64
	Target *int64
}

// auditEvents lists every audit event, oldest first.
func auditEvents(t *testing.T, conn *pgx.Conn) []auditEvent {
	t.Helper()

	rows, err := conn.Query(t.Context(), "SELECT action, actor_user_id, target_user_id FROM audit_events ORDER BY id")
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[auditEvent])
	require.NoError(t, err)
	return events
}

// An event names an actor, a target, or both; only those that the constraint
// audit_events_party lists may name neither.
func TestAuditEventChecks(t *testing.T) {
	conn := migratedConn(t)
	id := auditEventUser(t, conn)
	const insert = "INSERT INTO audit_events (occurred_at, action, actor_user_id, target_user_id) VALUES (now(), 'test', $1, $2)"

	for _, c := range []struct {
		name          string
		actor, target *int64
	}{
		{"actor only", &id, nil},
		{"target only", nil, &id},
		{"both", &id, &id},
	} {
		_, err := conn.Exec(t.Context(), insert, c.actor, c.target)
		require.NoError(t, err, c.name)
	}
	for _, action := range []string{
		"limits-cleared", "system-email-removed", "database-restored",
		"maintenance-started", "maintenance-ended", "member-passwords-expired",
	} {
		_, err := conn.Exec(t.Context(), "INSERT INTO audit_events (occurred_at, action) VALUES (now(), $1)", action)
		require.NoError(t, err, action)
	}

	_, err := conn.Exec(t.Context(), insert, nil, nil)

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, checkViolation, pgErr.Code)
	assert.Equal(t, "audit_events_party", pgErr.ConstraintName)
}
