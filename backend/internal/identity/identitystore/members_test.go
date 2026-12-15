package identitystore

import (
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/members"
	"amplop/internal/util/memberid"
)

// memberAccounts are the accounts [newMemberAccounts] saves.
type memberAccounts struct {
	db     *DB
	conn   *pgx.Conn
	admin  int64
	member int64
}

// newMemberAccounts saves an administrator and an active member.
func newMemberAccounts(t *testing.T) memberAccounts {
	t.Helper()

	db, conn := setupStorage(t)
	f := memberAccounts{db: db, conn: conn}
	require.NoError(t, conn.QueryRow(t.Context(),
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now()) RETURNING id").Scan(&f.admin))
	require.NoError(t, conn.QueryRow(t.Context(),
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ('member@example.com', 'unused', 'member', now()) RETURNING id").Scan(&f.member))
	return f
}

// memberSnapshot returns every row about the account with userID, including
// the audit events targeting it.
func memberSnapshot(t *testing.T, conn *pgx.Conn, userID int64) string {
	t.Helper()

	var snapshot string
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT jsonb_build_array(
		(SELECT jsonb_agg(to_jsonb(t)) FROM users t WHERE id = $1),
		(SELECT jsonb_agg(to_jsonb(t)) FROM user_totp t WHERE user_id = $1),
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM totp_backup_codes t WHERE user_id = $1),
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM totp_attempts t WHERE user_id = $1),
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM sessions t WHERE user_id = $1),
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM sign_in_challenges t WHERE user_id = $1),
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM email_verification_links t WHERE user_id = $1),
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM password_reset_links t WHERE user_id = $1),
		(SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM audit_events t WHERE target_user_id = $1)
	)::text`, userID).Scan(&snapshot))
	return snapshot
}

// memberRowCount counts the rows in table whose user_id is userID.
func memberRowCount(t *testing.T, conn *pgx.Conn, table string, userID int64) int {
	t.Helper()

	var count int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE user_id = $1", userID).Scan(&count))
	return count
}

// memberEvent is the audit event a status change records.
func memberEvent(action string, actor, target int64) auditEvent {
	return auditEvent{Action: action, Actor: &actor, Target: &target}
}

// An action storage does not know rolls back without saving anything.
func TestUpdateMemberUnknownAction(t *testing.T) {
	f := newMemberAccounts(t)
	before := memberSnapshot(t, f.conn, f.member)

	_, err := f.db.UpdateMember(t.Context(), memberid.From(f.admin), memberid.From(f.member), func(members.State) (members.Change, error) {
		return members.Change{Action: members.ActionReactivate + 1, At: requestNow}, nil
	})

	require.Error(t, err)
	assert.Equal(t, before, memberSnapshot(t, f.conn, f.member))
}
