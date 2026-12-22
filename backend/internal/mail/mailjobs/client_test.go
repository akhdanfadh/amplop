package mailjobs

import (
	"context"
	"encoding/base64"
	"fmt"
	"strconv"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailstore"
	"amplop/internal/mail/provider"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// firstAccountID is the first connected account's ID in a [clientStack],
// far from the members' IDs, which start at 1: a job keyed by an
// account's ID then never passes for one keyed by its member's.
const firstAccountID = 101

// clientStack returns a migrated database with an administrator,
// admin@example.com, connected accounts numbered from [firstAccountID],
// the mail area's storage saving workflows through a [Client], and a
// connection for checks. All close when the test ends.
func clientStack(t *testing.T) (*mailstore.DB, *pgx.Conn, string) {
	t.Helper()

	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	_, err = conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now())")
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), fmt.Sprintf("ALTER TABLE connected_accounts ALTER COLUMN id RESTART WITH %d", firstAccountID))
	require.NoError(t, err)

	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	client := NewClient(kit)
	pool, err := postgres.Open(t.Context(), databaseSettings(url), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return mailstore.New(pool, client), conn, url
}

// syncWorkflows lists the sync workflows saved in DBOS's tables:
// each one's status, queue, deduplication ID, and decoded input. DBOS saves
// an input in workflow_input, as base64-encoded JSON.
func syncWorkflows(t *testing.T, conn *pgx.Conn) [][4]string {
	t.Helper()
	rows, err := conn.Query(t.Context(), `
		SELECT s.status, coalesce(s.queue_name, ''), coalesce(s.deduplication_id, ''), coalesce(i.inputs, '')
		FROM dbos.workflow_status s LEFT JOIN dbos.workflow_input i USING (workflow_uuid)
		WHERE s.name = $1`, syncWorkflow)
	require.NoError(t, err)
	var saved [][4]string
	for rows.Next() {
		var w [4]string
		require.NoError(t, rows.Scan(&w[0], &w[1], &w[2], &w[3]))
		decoded, err := base64.StdEncoding.DecodeString(w[3])
		require.NoError(t, err)
		w[3] = string(decoded)
		saved = append(saved, w)
	}
	require.NoError(t, rows.Err())
	return saved
}

// connectAdmin connects a Gmail account for admin@example.com through db.
func connectAdmin(t *testing.T, db *mailstore.DB, conn *pgx.Conn) (connectedaccount.Account, error) {
	t.Helper()
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	var admin int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT id FROM users WHERE email = 'admin@example.com'").Scan(&admin))
	identity := connectedaccount.Identity{Subject: "100000000000000000001", Email: "admin@example.com"}
	return connectAccount(t, db, ring, admin, identity, "refresh-1")
}

// connectAccount saves identity as a Gmail account of userID through db,
// with refreshToken sealed by ring for it, and returns the account or
// storage's error.
func connectAccount(t *testing.T, db *mailstore.DB, ring *encryption.Keyring, userID int64, identity connectedaccount.Identity, refreshToken string) (connectedaccount.Account, error) {
	t.Helper()
	account := connectedaccount.NewAccount{
		UserID: memberid.From(userID), Provider: provider.Gmail,
		Email: identity.Email, Subject: identity.Subject, CreatedAt: microtime.Now().UTC(),
	}
	return db.InsertConnectedAccount(t.Context(), account, func(accountID int64) (connectedaccount.Credential, error) {
		keyID, ciphertext, err := ring.Seal(sensitive.NewText(refreshToken), refreshTokenOwner(userID, accountID))
		return connectedaccount.Credential{KeyID: keyID, Ciphertext: ciphertext}, err
	})
}

// refreshTokenOwner returns the owner that userID's account accountID's
// refresh token is bound to. It repeats connectedaccount's tokenOwner,
// whose bytes that package's TestTokenOwner holds: outgoing messages'
// tests here need a token connectedaccount opens.
func refreshTokenOwner(userID, accountID int64) string {
	return "connected-account:" + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(accountID, 10) + ":google-refresh-token"
}

// Connecting an account saves its sync on the Google queue, with the
// account's deduplication ID and only its ID as input; a second sync of the
// account is not saved while the first waits, and leaves its transaction
// usable.
func TestClientSync(t *testing.T) {
	// Given storage that saves workflows with a Client.
	db, conn, url := clientStack(t)

	// When an account is connected, and its sync enqueued again.
	account, err := connectAdmin(t, db, conn)
	require.NoError(t, err)
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	client := NewClient(kit)
	tx, err := conn.Begin(t.Context())
	require.NoError(t, err)
	enqueued, err := client.EnqueueSync(t.Context(), tx, account.ID)
	require.NoError(t, err)
	_, usable := tx.Exec(t.Context(), "SELECT 1")
	require.NoError(t, tx.Commit(t.Context()))

	// Then one sync waits, and the second was not saved.
	assert.False(t, enqueued)
	require.NoError(t, usable)
	saved := syncWorkflows(t, conn)
	require.Len(t, saved, 1)
	assert.Equal(t, "ENQUEUED", saved[0][0])
	assert.Equal(t, googleQueue, saved[0][1])
	assert.Equal(t, syncDeduplication(account.ID), saved[0][2])
	assert.Contains(t, saved[0][3], `"AccountID":`+strconv.FormatInt(account.ID, 10))
}

// A connect that fails as it commits rolls its sync back with it, so no job
// copies an account that was never saved.
func TestClientSyncRollback(t *testing.T) {
	// Given storage whose sync states fail as they commit, after the job is
	// saved.
	db, conn, _ := clientStack(t)
	_, err := conn.Exec(t.Context(), `CREATE FUNCTION reject_state() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'connect rejected'; END $$`)
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "CREATE CONSTRAINT TRIGGER reject_write AFTER INSERT ON sync_states DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_state()")
	require.NoError(t, err)

	// When an account is connected.
	_, err = connectAdmin(t, db, conn)

	// Then the connect fails, and neither the account nor its job is saved.
	require.ErrorContains(t, err, "connect rejected")
	assert.Empty(t, syncWorkflows(t, conn))
	var accounts int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM connected_accounts").Scan(&accounts))
	assert.Equal(t, 0, accounts)
}
