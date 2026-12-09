package mailjobs

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
)

// Removals are retried 5 more times, waiting 1, 2, 4, 8, then 15
// minutes, as the backend README promises.
func TestRevokeRetryPolicy(t *testing.T) {
	assert.Equal(t, dbosutil.Retries{Attempts: 5, Base: time.Minute, Ceiling: 15 * time.Minute}, DefaultWaits().RevokeRetries)
}

// accountRemovalWorkflows lists the account removal workflows saved in
// DBOS's tables, by status.
func accountRemovalWorkflows(t *testing.T, conn *pgx.Conn) []string {
	t.Helper()
	rows, err := conn.Query(t.Context(), "SELECT status FROM dbos.workflow_status WHERE name = $1", accountRemovalWorkflow)
	require.NoError(t, err)
	statuses, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	return statuses
}

// A disconnect saves the removal for the worker, whose input holds only
// the removal's ID, never the token.
func TestClientAccountRemoval(t *testing.T) {
	// Given a member with a connected account, through storage that saves
	// workflows with a Client.
	db, conn, _ := clientStack(t)
	var member int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&member))
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	account, err := connectAccount(t, db, ring, member, connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}, "refresh-secret-1")
	require.NoError(t, err)

	// When the member disconnects it.
	_, err = db.DeleteConnectedAccount(t.Context(), memberid.From(member), account.ID)
	require.NoError(t, err)

	// Then its removal waits in the Google queue, holding no token or
	// email.
	assert.Equal(t, []string{"ENQUEUED"}, accountRemovalWorkflows(t, conn))
	var input, queue string
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT i.inputs, s.queue_name FROM dbos.workflow_input i
		JOIN dbos.workflow_status s USING (workflow_uuid) WHERE s.name = $1`, accountRemovalWorkflow).Scan(&input, &queue))
	assert.Equal(t, googleQueue, queue)
	decoded, err := base64.StdEncoding.DecodeString(input)
	require.NoError(t, err)
	assert.Contains(t, string(decoded), `"RemovalID"`)
	assert.NotContains(t, string(decoded), "refresh")
	assert.NotContains(t, string(decoded), "@")
}

// A disconnect that fails as it commits rolls its removal job back with
// it, and keeps the account.
func TestClientRemovalRollback(t *testing.T) {
	// Given a connected account, and removals that fail as they commit,
	// after the job is saved.
	db, conn, _ := clientStack(t)
	var member int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&member))
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	account, err := connectAccount(t, db, ring, member, connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}, "refresh-secret-1")
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), `CREATE FUNCTION reject_removal() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'removal rejected'; END $$`)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "CREATE CONSTRAINT TRIGGER reject_write AFTER INSERT ON account_removals DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_removal()")
	require.NoError(t, err)

	// When the member disconnects it.
	_, err = db.DeleteConnectedAccount(t.Context(), memberid.From(member), account.ID)

	// Then the disconnect fails, the account stays, and no job is saved,
	// the search index's removal included.
	require.ErrorContains(t, err, "removal rejected")
	listed, err := db.ListConnectedAccounts(t.Context(), memberid.From(member))
	require.NoError(t, err)
	require.Len(t, listed, 1)
	assert.Equal(t, account, listed[0].Account)
	assert.Empty(t, accountRemovalWorkflows(t, conn))
	assert.Zero(t, runs(t, conn, searchAccountRemovalWorkflow))
}
