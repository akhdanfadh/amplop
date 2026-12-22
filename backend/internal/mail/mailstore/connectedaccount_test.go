package mailstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// connectedAccountsTest is a migrated database with two members, and the
// key that seals their accounts' refresh tokens.
type connectedAccountsTest struct {
	db          *DB
	conn        *pgx.Conn
	ring        *encryption.Keyring
	member      int64
	otherMember int64
}

// fakeAccountJobs saves each account removal job as a row of
// test_account_removal_jobs, each account content deletion as a row of
// test_account_content_jobs, and each sync job as a row of
// test_sync_jobs, in the caller's transaction, or fails with
// removalErr, contentErr, or syncErr. A second sync job of one account is
// not saved, as DBOS's deduplication refuses it. Search jobs are saved as
// [fakeSearchJobs] does.
type fakeAccountJobs struct {
	fakeSearchJobs
	removalErr error
	contentErr error
	syncErr    error
}

func (w fakeAccountJobs) EnqueueAccountContentDeletion(ctx context.Context, tx pgx.Tx, accountID int64) error {
	if w.contentErr != nil {
		return w.contentErr
	}
	_, err := tx.Exec(ctx, "INSERT INTO test_account_content_jobs (account_id) VALUES ($1)", accountID)
	return err
}

func (w fakeAccountJobs) EnqueueAccountRemoval(ctx context.Context, tx pgx.Tx, removalID int64) error {
	if w.removalErr != nil {
		return w.removalErr
	}
	_, err := tx.Exec(ctx, "INSERT INTO test_account_removal_jobs (removal_id) VALUES ($1)", removalID)
	return err
}

func (w fakeAccountJobs) EnqueueSync(ctx context.Context, tx pgx.Tx, accountID int64) (bool, error) {
	if w.syncErr != nil {
		return false, w.syncErr
	}
	tag, err := tx.Exec(ctx, "INSERT INTO test_sync_jobs (account_id) VALUES ($1) ON CONFLICT DO NOTHING", accountID)
	return tag.RowsAffected() == 1, err
}

// createJobTables creates the tables fakeAccountJobs saves jobs in.
func createJobTables(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	_, err := conn.Exec(t.Context(), "CREATE TABLE test_account_removal_jobs (removal_id bigint NOT NULL)")
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "CREATE TABLE test_sync_jobs (account_id bigint NOT NULL UNIQUE)")
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "CREATE TABLE test_account_content_jobs (account_id bigint NOT NULL)")
	require.NoError(t, err)
}

// syncJobs lists the account IDs of the saved sync jobs.
func (c connectedAccountsTest) syncJobs(t *testing.T) []int64 {
	t.Helper()
	rows, err := c.conn.Query(t.Context(), "SELECT account_id FROM test_sync_jobs ORDER BY account_id")
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	require.NoError(t, err)
	return ids
}

// syncStatus returns account accountID's sync status, or "" when it has
// no sync state.
func (c connectedAccountsTest) syncStatus(t *testing.T, accountID int64) string {
	t.Helper()
	var status string
	err := c.conn.QueryRow(t.Context(), "SELECT status FROM sync_states WHERE connected_account_id = $1", accountID).Scan(&status)
	if errors.Is(err, pgx.ErrNoRows) {
		return ""
	}
	require.NoError(t, err)
	return status
}

// contentJobs lists the account IDs of the saved account content
// deletions.
func (c connectedAccountsTest) contentJobs(t *testing.T) []int64 {
	t.Helper()
	rows, err := c.conn.Query(t.Context(), "SELECT account_id FROM test_account_content_jobs ORDER BY account_id")
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	require.NoError(t, err)
	return ids
}

// removalJobs lists the removal IDs of the saved jobs.
func (c connectedAccountsTest) removalJobs(t *testing.T) []int64 {
	t.Helper()
	rows, err := c.conn.Query(t.Context(), "SELECT removal_id FROM test_account_removal_jobs ORDER BY removal_id")
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	require.NoError(t, err)
	return ids
}

func newConnectedAccountsTest(t *testing.T) connectedAccountsTest {
	t.Helper()
	db, conn := setupStorage(t)
	createJobTables(t, conn)
	createSearchJobTables(t, conn)
	db = New(db.pool, fakeAccountJobs{})
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	return connectedAccountsTest{
		db:          db,
		conn:        conn,
		ring:        ring,
		member:      insertConnectingMember(t, conn, "member@example.com"),
		otherMember: insertConnectingMember(t, conn, "other@example.com"),
	}
}

// insertConnectingMember adds a member with email and returns their ID.
func insertConnectingMember(t *testing.T, conn *pgx.Conn, email string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'unused', 'member', now()) RETURNING id", email).Scan(&id))
	return id
}

// storedCiphertext returns the sealed refresh token in account accountID's
// row and the ID of the key that sealed it.
func (c connectedAccountsTest) storedCiphertext(t *testing.T, accountID int64) (string, []byte) {
	t.Helper()
	var keyID string
	var ciphertext []byte
	require.NoError(t, c.conn.QueryRow(t.Context(),
		"SELECT refresh_token_key_id, refresh_token_ciphertext FROM connected_accounts WHERE id = $1", accountID).Scan(&keyID, &ciphertext))
	return keyID, ciphertext
}

// storedToken returns the refresh token in account accountID's row, opened
// with the owner it is bound to.
func (c connectedAccountsTest) storedToken(t *testing.T, userID, accountID int64) string {
	t.Helper()
	keyID, ciphertext := c.storedCiphertext(t, accountID)
	token, err := c.ring.Open(keyID, ciphertext, refreshTokenOwner(userID, accountID))
	require.NoError(t, err)
	return token.Reveal()
}

// insert saves identity as a Gmail account of userID, with refreshToken
// sealed for it, through storage, and returns the account or storage's
// error.
func (c connectedAccountsTest) insert(t *testing.T, userID int64, identity connectedaccount.Identity, refreshToken string) (connectedaccount.Account, error) {
	t.Helper()
	account := connectedaccount.NewAccount{
		UserID: memberid.From(userID), Provider: connectedaccount.ProviderGmail,
		Email: identity.Email, Subject: identity.Subject, CreatedAt: microtime.Now().UTC(),
	}
	return c.db.InsertConnectedAccount(t.Context(), account, func(accountID int64) (connectedaccount.Credential, error) {
		return c.seal(t, userID, accountID, refreshToken), nil
	})
}

// reconnect saves identity's email and refreshToken, sealed, as userID's
// account accountID's through storage, and returns the account or
// storage's error.
func (c connectedAccountsTest) reconnect(t *testing.T, userID, accountID int64, identity connectedaccount.Identity, refreshToken string) (connectedaccount.Account, error) {
	t.Helper()
	return c.db.UpdateConnectedAccount(t.Context(), memberid.From(userID), accountID, func(connectedaccount.Account) (connectedaccount.Reconnection, error) {
		return connectedaccount.Reconnection{Email: identity.Email, Credential: c.seal(t, userID, accountID, refreshToken)}, nil
	})
}

// list returns userID's accounts, oldest first, as storage lists them,
// without their credentials.
func (c connectedAccountsTest) list(t *testing.T, userID int64) ([]connectedaccount.Account, error) {
	t.Helper()
	stored, err := c.db.ListConnectedAccounts(t.Context(), memberid.From(userID))
	if err != nil {
		return nil, err
	}
	accounts := make([]connectedaccount.Account, 0, len(stored))
	for _, account := range stored {
		accounts = append(accounts, account.Account)
	}
	return accounts, nil
}

// countConnectedAccounts returns how many accounts are saved for anyone.
func (c connectedAccountsTest) countConnectedAccounts(t *testing.T) int64 {
	t.Helper()
	var count int64
	require.NoError(t, c.conn.QueryRow(t.Context(), "SELECT count(*) FROM connected_accounts").Scan(&count))
	return count
}

var (
	alexIdentity  = connectedaccount.Identity{Subject: "100000000000000000001", Email: "alex@example.com"}
	blairIdentity = connectedaccount.Identity{Subject: "100000000000000000002", Email: "blair@example.com"}
)

func TestConnectedAccountStorage(t *testing.T) {
	c := newConnectedAccountsTest(t)
	connectedAt := time.Date(2031, 5, 6, 7, 8, 9, 0, time.UTC)
	saved := connectedaccount.NewAccount{
		UserID: memberid.From(c.member), Provider: connectedaccount.ProviderGmail,
		Email: alexIdentity.Email, Subject: alexIdentity.Subject, CreatedAt: connectedAt,
	}

	account, err := c.db.InsertConnectedAccount(t.Context(), saved, func(accountID int64) (connectedaccount.Credential, error) {
		return c.seal(t, c.member, accountID, "refresh-1"), nil
	})
	require.NoError(t, err)

	assert.Equal(t, memberid.From(c.member), account.UserID)
	assert.Equal(t, connectedaccount.ProviderGmail, account.Provider)
	assert.Equal(t, "alex@example.com", account.Email)
	assert.Equal(t, alexIdentity.Subject, account.Subject)
	assert.Nil(t, account.NeedsReconnectSince)
	assert.Equal(t, connectedAt, account.CreatedAt)
	_, ciphertext := c.storedCiphertext(t, account.ID)
	assert.NotContains(t, string(ciphertext), "refresh-1", "the token is stored sealed")
	assert.Equal(t, "refresh-1", c.storedToken(t, c.member, account.ID))
	accounts, err := c.list(t, c.member)
	require.NoError(t, err)
	assert.Equal(t, []connectedaccount.Account{account}, accounts)
}

func TestConnectedAccountConnectTwice(t *testing.T) {
	c := newConnectedAccountsTest(t)
	first, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)

	_, err = c.insert(t, c.member, alexIdentity, "refresh-2")

	require.ErrorIs(t, err, connectedaccount.ErrAlreadyConnected)
	assert.Equal(t, int64(1), c.countConnectedAccounts(t))
	assert.Equal(t, "refresh-1", c.storedToken(t, c.member, first.ID))
	assert.Equal(t, []int64{first.ID}, c.syncJobs(t), "only the first connect saves a full sync")
}

// A connected account starts with its sync state waiting for the full
// sync saved with it.
func TestConnectedAccountSyncSaved(t *testing.T) {
	c := newConnectedAccountsTest(t)

	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")

	require.NoError(t, err)
	assert.Equal(t, "waiting", c.syncStatus(t, account.ID))
	assert.Equal(t, []int64{account.ID}, c.syncJobs(t))
}

// A full sync that cannot be saved rolls the connect back, so no account
// is left without one.
func TestConnectedAccountSyncFails(t *testing.T) {
	c := newConnectedAccountsTest(t)
	failed := errors.New("queue unavailable")

	failing := c
	failing.db = New(c.db.pool, fakeAccountJobs{syncErr: failed})

	_, err := failing.insert(t, c.member, alexIdentity, "refresh-1")

	require.ErrorIs(t, err, failed)
	assert.Equal(t, int64(0), c.countConnectedAccounts(t))
	var states int
	require.NoError(t, c.conn.QueryRow(t.Context(), "SELECT count(*) FROM sync_states").Scan(&states))
	assert.Equal(t, 0, states)
}

// Two members may each connect the same Google account, with their own
// token.
func TestConnectedAccountSameAccountTwoMembers(t *testing.T) {
	c := newConnectedAccountsTest(t)
	first, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)

	second, err := c.insert(t, c.otherMember, alexIdentity, "refresh-2")
	require.NoError(t, err)

	assert.Equal(t, int64(2), c.countConnectedAccounts(t))
	assert.Equal(t, "refresh-1", c.storedToken(t, c.member, first.ID))
	assert.Equal(t, "refresh-2", c.storedToken(t, c.otherMember, second.ID))
}

// A connect of a Google account during another connect of it waits for
// it, then is told the account is already connected: it is saved once.
func TestConnectedAccountConnectDuringConnect(t *testing.T) {
	// Given a connect of the account that has saved it and not committed,
	// imitating InsertConnectedAccount's colour lock and insert.
	c := newConnectedAccountsTest(t)
	first, err := c.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Rollback(context.Background()) })
	_, err = first.Exec(t.Context(), "SELECT pg_advisory_xact_lock(hashtextextended('amplop.account-color:' || $1::bigint::text, 0))", c.member)
	require.NoError(t, err)
	_, err = first.Exec(t.Context(), `INSERT INTO connected_accounts (user_id, provider, email, oauth_subject, refresh_token_key_id, refresh_token_ciphertext, color, created_at)
		VALUES ($1, 'gmail', $2, $3, '1', '\x01', 1, now())`, c.member, alexIdentity.Email, alexIdentity.Subject)
	require.NoError(t, err)

	// When the member connects it again meanwhile, and the first commits.
	account := connectedaccount.NewAccount{UserID: memberid.From(c.member), Provider: connectedaccount.ProviderGmail, Email: alexIdentity.Email, Subject: alexIdentity.Subject, CreatedAt: microtime.Now().UTC()}
	second := postgrestest.Blocked(t, c.conn, func() error {
		_, err := c.db.InsertConnectedAccount(t.Context(), account, func(int64) (connectedaccount.Credential, error) {
			return connectedaccount.Credential{KeyID: "1", Ciphertext: []byte{2}}, nil
		})
		return err
	}, "the second connect waits for the first")
	require.NoError(t, first.Commit(t.Context()))

	// Then the second is refused, and the account is saved once.
	require.ErrorIs(t, postgrestest.Receive(t, second), connectedaccount.ErrAlreadyConnected)
	assert.Equal(t, int64(1), c.countConnectedAccounts(t))
}

func TestConnectedAccountReconnect(t *testing.T) {
	// Given an account whose token Google refused.
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	_, err = c.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", account.ID)
	require.NoError(t, err)

	// When the member reconnects it, and Google now reports another email.
	renamed := connectedaccount.Identity{Subject: alexIdentity.Subject, Email: "alex.rivera@example.com"}
	reconnected, err := c.reconnect(t, c.member, account.ID, renamed, "refresh-2")
	require.NoError(t, err)

	// Then it is the same account, working again with the new token.
	assert.Equal(t, account.ID, reconnected.ID)
	assert.Equal(t, account.CreatedAt, reconnected.CreatedAt)
	assert.Equal(t, "alex.rivera@example.com", reconnected.Email)
	assert.Nil(t, reconnected.NeedsReconnectSince)
	assert.Equal(t, "refresh-2", c.storedToken(t, c.member, account.ID))
}

// An update that refuses the account it is given saves nothing and
// returns its error.
func TestConnectedAccountUpdateRefused(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	refused := errors.New("another Google account")

	_, err = c.db.UpdateConnectedAccount(t.Context(), memberid.From(c.member), account.ID, func(current connectedaccount.Account) (connectedaccount.Reconnection, error) {
		return connectedaccount.Reconnection{Email: blairIdentity.Email, Credential: c.seal(t, c.member, account.ID, "refresh-2")}, refused
	})

	require.ErrorIs(t, err, refused)
	accounts, err := c.list(t, c.member)
	require.NoError(t, err)
	assert.Equal(t, []connectedaccount.Account{account}, accounts)
	assert.Equal(t, "refresh-1", c.storedToken(t, c.member, account.ID))
}

func TestConnectedAccountReconnectOtherMembersAccount(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)

	_, err = c.reconnect(t, c.otherMember, account.ID, alexIdentity, "refresh-2")

	require.ErrorIs(t, err, connectedaccount.ErrNotFound)
	assert.Equal(t, "refresh-1", c.storedToken(t, c.member, account.ID))
}

// A reconnect during a disconnect of the account waits for it, then finds
// the account gone.
func TestConnectedAccountReconnectDuringDisconnect(t *testing.T) {
	// Given a disconnect that has deleted the account and not committed,
	// imitating DeleteConnectedAccount's delete.
	c := newConnectedAccountsTest(t)
	account, _ := c.connectAlex(t)
	disconnect, err := c.db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = disconnect.Rollback(context.Background()) })
	_, err = disconnect.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", account.ID)
	require.NoError(t, err)

	// When the member reconnects it meanwhile, and the disconnect commits.
	called := false
	reconnected := postgrestest.Blocked(t, c.conn, func() error {
		_, err := c.db.UpdateConnectedAccount(t.Context(), memberid.From(c.member), account.ID, func(connectedaccount.Account) (connectedaccount.Reconnection, error) {
			called = true
			return connectedaccount.Reconnection{Email: alexIdentity.Email, Credential: connectedaccount.Credential{KeyID: "1", Ciphertext: []byte{2}}}, nil
		})
		return err
	}, "the reconnect waits for the disconnect")
	require.NoError(t, disconnect.Commit(t.Context()))

	// Then the reconnect is not found, before update is called.
	require.ErrorIs(t, postgrestest.Receive(t, reconnected), connectedaccount.ErrNotFound)
	assert.False(t, called)
	assert.Equal(t, int64(0), c.countConnectedAccounts(t))
}

func TestConnectedAccountList(t *testing.T) {
	c := newConnectedAccountsTest(t)
	first, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	_, err = c.insert(t, c.otherMember, alexIdentity, "refresh-2")
	require.NoError(t, err)
	second, err := c.insert(t, c.member, blairIdentity, "refresh-3")
	require.NoError(t, err)

	accounts, err := c.list(t, c.member)
	require.NoError(t, err)

	assert.Equal(t, []connectedaccount.Account{first, second}, accounts)
}

// Each account takes the lowest colour the member's other accounts use
// least, so a disconnect frees its colour for the next, and a ninth
// account starts the eight again.
func TestConnectedAccountColor(t *testing.T) {
	c := newConnectedAccountsTest(t)
	connect := func(userID int64, n int) connectedaccount.Account {
		identity := connectedaccount.Identity{Subject: fmt.Sprintf("2000000000000000000%02d", n), Email: fmt.Sprintf("a%d@example.com", n)}
		account, err := c.insert(t, userID, identity, "refresh")
		require.NoError(t, err)
		return account
	}
	var colors []int
	var accounts []connectedaccount.Account
	for n := range 3 {
		account := connect(c.member, n)
		accounts = append(accounts, account)
		colors = append(colors, account.Color)
	}
	_, err := c.db.DeleteConnectedAccount(t.Context(), memberid.From(c.member), accounts[1].ID)
	require.NoError(t, err)

	colors = append(colors, connect(c.member, 3).Color, connect(c.otherMember, 4).Color)
	for n := 5; n < 11; n++ {
		colors = append(colors, connect(c.member, n).Color)
	}

	assert.Equal(t, []int{1, 2, 3, 2, 1, 4, 5, 6, 7, 8, 1}, colors,
		"a freed colour is reused; another member's accounts count apart; the ninth wraps")
	listed, err := c.list(t, c.member)
	require.NoError(t, err)
	assert.Equal(t, 1, listed[0].Color, "the list carries the colour")
}

func TestConnectedAccountRename(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)

	renamed, err := c.db.RenameConnectedAccount(t.Context(), memberid.From(c.member), account.ID, "Studio")
	require.NoError(t, err)
	listed, err := c.list(t, c.member)
	require.NoError(t, err)
	cleared, err := c.db.RenameConnectedAccount(t.Context(), memberid.From(c.member), account.ID, "")
	require.NoError(t, err)

	account.Name = "Studio"
	assert.Equal(t, account, renamed.Account)
	assert.Equal(t, []connectedaccount.Account{account}, listed)
	assert.Empty(t, cleared.Name)
	var stored *string
	require.NoError(t, c.conn.QueryRow(t.Context(), "SELECT name FROM connected_accounts WHERE id = $1", account.ID).Scan(&stored))
	assert.Nil(t, stored, "a cleared name is NULL")
}

func TestAccountRenameOtherMember(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.otherMember, alexIdentity, "refresh-1")
	require.NoError(t, err)

	_, err = c.db.RenameConnectedAccount(t.Context(), memberid.From(c.member), account.ID, "Studio")

	require.ErrorIs(t, err, connectedaccount.ErrNotFound)
}

// A connect waits for another connect of the same member to commit, so
// the two never take the same colour.
func TestAccountColorDuringConnect(t *testing.T) {
	// Given another connect of the member that holds the colour lock and
	// has saved its account, colour 1, but not committed.
	c := newConnectedAccountsTest(t)
	tx, err := c.conn.Begin(t.Context())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), "SELECT pg_advisory_xact_lock(hashtextextended('amplop.account-color:' || $1::bigint::text, 0))", c.member)
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), `INSERT INTO connected_accounts (user_id, provider, email, oauth_subject, refresh_token_key_id, refresh_token_ciphertext, color, created_at)
		VALUES ($1, 'gmail', 'other@example.com', 'sub-other', '1', '\x01', 1, now())`, c.member)
	require.NoError(t, err)

	// When this connect starts, and the other commits once it waits.
	var connected connectedaccount.Account
	account := connectedaccount.NewAccount{UserID: memberid.From(c.member), Provider: connectedaccount.ProviderGmail, Email: alexIdentity.Email, Subject: alexIdentity.Subject, CreatedAt: microtime.Now().UTC()}
	done := postgrestest.Blocked(t, c.db.pool, func() (err error) {
		connected, err = c.db.InsertConnectedAccount(t.Context(), account, func(int64) (connectedaccount.Credential, error) {
			return connectedaccount.Credential{KeyID: "1", Ciphertext: []byte{1}}, nil
		})
		return err
	}, "the connect waits for the colour lock")
	require.NoError(t, tx.Commit(t.Context()))

	// Then it takes the next colour.
	require.NoError(t, postgrestest.Receive(t, done))
	assert.Equal(t, 2, connected.Color)
}

func TestConnectedAccountListEmpty(t *testing.T) {
	c := newConnectedAccountsTest(t)

	accounts, err := c.list(t, c.member)
	require.NoError(t, err)

	assert.NotNil(t, accounts)
	assert.Empty(t, accounts)
}

// A disconnect deletes the account, keeps its token as a removal, and
// saves the job that revokes it, which needs only the removal's ID.
func TestConnectedAccountDisconnect(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	keyID, ciphertext := c.storedCiphertext(t, account.ID)

	disconnected, err := c.db.DeleteConnectedAccount(t.Context(), memberid.From(c.member), account.ID)
	require.NoError(t, err)

	assert.Equal(t, account, disconnected.Account)
	assert.Equal(t, int64(0), c.countConnectedAccounts(t))
	jobs := c.removalJobs(t)
	require.Len(t, jobs, 1)
	removal, err := c.db.ReadAccountRemoval(t.Context(), jobs[0])
	require.NoError(t, err)
	assert.Equal(t, connectedaccount.Removal{
		UserID: memberid.From(c.member), AccountID: account.ID,
		Credential: connectedaccount.Credential{KeyID: keyID, Ciphertext: ciphertext},
	}, removal)
	assert.Equal(t, []int64{account.ID}, c.contentJobs(t))

	t.Run("again", func(t *testing.T) {
		_, err := c.db.DeleteConnectedAccount(t.Context(), memberid.From(c.member), account.ID)

		require.ErrorIs(t, err, connectedaccount.ErrNotFound)
		assert.Len(t, c.removalJobs(t), 1)
	})
}

func TestConnectedAccountDisconnectOtherMembersAccount(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)

	_, err = c.db.DeleteConnectedAccount(t.Context(), memberid.From(c.otherMember), account.ID)

	require.ErrorIs(t, err, connectedaccount.ErrNotFound)
	assert.Equal(t, int64(1), c.countConnectedAccounts(t))
	assert.Empty(t, c.removalJobs(t))
}

// A disconnect whose jobs cannot be saved keeps the account and saves no
// removal and no content deletion.
func TestDisconnectRollback(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	failed := errors.New("enqueue failed")

	_, removalErr := New(c.db.pool, fakeAccountJobs{removalErr: failed}).DeleteConnectedAccount(t.Context(), memberid.From(c.member), account.ID)
	_, contentErr := New(c.db.pool, fakeAccountJobs{contentErr: failed}).DeleteConnectedAccount(t.Context(), memberid.From(c.member), account.ID)

	require.ErrorIs(t, removalErr, failed)
	require.ErrorIs(t, contentErr, failed)
	assert.Empty(t, c.removalJobs(t))
	assert.Empty(t, c.contentJobs(t))
	assert.Equal(t, int64(1), c.countConnectedAccounts(t))
	var removals int64
	require.NoError(t, c.conn.QueryRow(t.Context(), "SELECT count(*) FROM account_removals").Scan(&removals))
	assert.Equal(t, int64(0), removals)
}

// Deleting a member deletes their accounts and tokens with them.
func TestConnectedAccountUserDeleted(t *testing.T) {
	c := newConnectedAccountsTest(t)
	_, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)

	_, err = c.conn.Exec(t.Context(), "DELETE FROM users WHERE id = $1", c.member)
	require.NoError(t, err)

	assert.Equal(t, int64(0), c.countConnectedAccounts(t))
}

// The table refuses what connectedaccount never saves, so a write that
// skips it cannot either.
func TestConnectedAccountsChecks(t *testing.T) {
	c := newConnectedAccountsTest(t)
	const insert = `INSERT INTO connected_accounts (user_id, provider, email, oauth_subject, refresh_token_key_id, refresh_token_ciphertext, color, created_at)
		VALUES ($1, $2, $3, $4, '1', $5, 1, now())`
	cases := []struct {
		name, provider, email, subject string
		ciphertext                     []byte
		constraint                     string
	}{
		{"unknown provider", "imap", "alex@example.com", "1", []byte{1}, "connected_accounts_provider_check"},
		{"uppercase ASCII in email", "gmail", "Alex@example.com", "1", []byte{1}, "connected_accounts_email_lowercase"},
		{"short email", "gmail", "a@", "1", []byte{1}, "connected_accounts_email_check"},
		{"empty subject", "gmail", "alex@example.com", "", []byte{1}, "connected_accounts_oauth_subject_check"},
		{"empty ciphertext", "gmail", "alex@example.com", "1", []byte{}, "connected_accounts_refresh_token_ciphertext_check"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := c.conn.Exec(t.Context(), insert, c.member, tc.provider, tc.email, tc.subject, tc.ciphertext)

			assert.Equal(t, refusal{Constraint: tc.constraint}, refusedBy(err))
		})
	}
}

// connectAlex connects alex for the member with refresh-1 and returns the
// account and its ciphertext.
func (c connectedAccountsTest) connectAlex(t *testing.T) (connectedaccount.Account, []byte) {
	t.Helper()
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	_, ciphertext := c.storedCiphertext(t, account.ID)
	return account, ciphertext
}

func TestAccountAccess(t *testing.T) {
	t.Run("saved", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, ciphertext := c.connectAlex(t)

		state, err := c.db.ReadConnectedAccountAccess(t.Context(), account.ID)
		require.NoError(t, err)

		keyID, _ := c.storedCiphertext(t, account.ID)
		assert.Equal(t, connectedaccount.AccessState{
			UserID:     memberid.From(c.member),
			Credential: connectedaccount.Credential{KeyID: keyID, Ciphertext: ciphertext},
		}, state)
	})

	// Work stops for an account Google refused or a deactivated member's, and
	// the state says which.
	t.Run("stopped", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, _ := c.connectAlex(t)
		_, err := c.conn.Exec(t.Context(), "UPDATE connected_accounts SET needs_reconnect_since = now() WHERE id = $1", account.ID)
		require.NoError(t, err)
		_, err = c.conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", c.member)
		require.NoError(t, err)

		state, err := c.db.ReadConnectedAccountAccess(t.Context(), account.ID)
		require.NoError(t, err)

		assert.True(t, state.NeedsReconnect)
		assert.True(t, state.Deactivated)
	})

	t.Run("gone", func(t *testing.T) {
		c := newConnectedAccountsTest(t)

		_, err := c.db.ReadConnectedAccountAccess(t.Context(), 1)

		require.ErrorIs(t, err, connectedaccount.ErrNotFound)
	})
}

func TestTokenReplace(t *testing.T) {
	t.Run("current", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, current := c.connectAlex(t)

		err := c.db.ReplaceConnectedAccountToken(t.Context(), account.ID, current, c.seal(t, c.member, account.ID, "refresh-2"))
		require.NoError(t, err)

		assert.Equal(t, "refresh-2", c.storedToken(t, c.member, account.ID))
	})

	// Google accepted the token the replacement comes from, so a refusal
	// another job recorded against that same token meanwhile is cleared.
	t.Run("marked meanwhile", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, current := c.connectAlex(t)
		require.NoError(t, c.db.MarkConnectedAccountReconnect(t.Context(), account.ID, current, microtime.Now()))

		err := c.db.ReplaceConnectedAccountToken(t.Context(), account.ID, current, c.seal(t, c.member, account.ID, "refresh-2"))
		require.NoError(t, err)

		accounts, err := c.list(t, c.member)
		require.NoError(t, err)
		assert.Nil(t, accounts[0].NeedsReconnectSince)
	})

	// A replacement for a token that is no longer saved, e.g. after a
	// reconnect, keeps the saved one.
	t.Run("changed", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, read := c.connectAlex(t)
		_, err := c.reconnect(t, c.member, account.ID, alexIdentity, "refresh-3")
		require.NoError(t, err)

		err = c.db.ReplaceConnectedAccountToken(t.Context(), account.ID, read, c.seal(t, c.member, account.ID, "refresh-2"))

		require.ErrorIs(t, err, connectedaccount.ErrCredentialChanged)
		assert.Equal(t, "refresh-3", c.storedToken(t, c.member, account.ID))
	})

	t.Run("gone", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, read := c.connectAlex(t)
		_, err := c.db.DeleteConnectedAccount(t.Context(), memberid.From(c.member), account.ID)
		require.NoError(t, err)

		err = c.db.ReplaceConnectedAccountToken(t.Context(), account.ID, read, c.seal(t, c.member, account.ID, "refresh-2"))

		require.ErrorIs(t, err, connectedaccount.ErrCredentialChanged)
		assert.Equal(t, int64(0), c.countConnectedAccounts(t))
	})
}

func TestReconnectMark(t *testing.T) {
	// The first refusal's time stays, and a reconnect clears it.
	t.Run("current", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, current := c.connectAlex(t)
		first := time.Date(2026, 11, 5, 12, 0, 0, 0, time.UTC)

		require.NoError(t, c.db.MarkConnectedAccountReconnect(t.Context(), account.ID, current, first))
		require.NoError(t, c.db.MarkConnectedAccountReconnect(t.Context(), account.ID, current, first.Add(time.Hour)))

		accounts, err := c.list(t, c.member)
		require.NoError(t, err)
		require.NotNil(t, accounts[0].NeedsReconnectSince)
		assert.Equal(t, first, *accounts[0].NeedsReconnectSince)
		reconnected, err := c.reconnect(t, c.member, account.ID, alexIdentity, "refresh-2")
		require.NoError(t, err)
		assert.Nil(t, reconnected.NeedsReconnectSince)
	})

	// A refusal of a token that is no longer saved, e.g. after a reconnect,
	// marks nothing.
	t.Run("changed", func(t *testing.T) {
		c := newConnectedAccountsTest(t)
		account, read := c.connectAlex(t)
		_, err := c.reconnect(t, c.member, account.ID, alexIdentity, "refresh-2")
		require.NoError(t, err)

		err = c.db.MarkConnectedAccountReconnect(t.Context(), account.ID, read, microtime.Now())

		require.ErrorIs(t, err, connectedaccount.ErrCredentialChanged)
		accounts, err := c.list(t, c.member)
		require.NoError(t, err)
		assert.Nil(t, accounts[0].NeedsReconnectSince)
	})
}

// seal returns refreshToken sealed for userID's account accountID, as the
// connectedaccount package seals it.
func (c connectedAccountsTest) seal(t *testing.T, userID, accountID int64, refreshToken string) connectedaccount.Credential {
	t.Helper()
	keyID, ciphertext, err := c.ring.Seal(sensitive.NewText(refreshToken), refreshTokenOwner(userID, accountID))
	require.NoError(t, err)
	return connectedaccount.Credential{KeyID: keyID, Ciphertext: ciphertext}
}

// refreshTokenOwner returns the owner that userID's account accountID's
// refresh token is bound to. It repeats connectedaccount's tokenOwner,
// whose bytes that package's TestTokenOwner holds: outgoing messages'
// tests here need a token connectedaccount opens.
func refreshTokenOwner(userID, accountID int64) string {
	return "connected-account:" + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(accountID, 10) + ":google-refresh-token"
}

// keepRemoval deletes account accountID and keeps its token as a removal,
// as a disconnect leaves it, and returns the removal's ID.
func (c connectedAccountsTest) keepRemoval(t *testing.T, accountID int64) int64 {
	t.Helper()
	var id int64
	require.NoError(t, c.conn.QueryRow(t.Context(), `INSERT INTO account_removals
		(user_id, account_id, provider, oauth_subject, refresh_token_key_id, refresh_token_ciphertext)
		SELECT user_id, id, provider, oauth_subject, refresh_token_key_id, refresh_token_ciphertext
		FROM connected_accounts WHERE id = $1 RETURNING id`, accountID).Scan(&id))
	_, err := c.conn.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", accountID)
	require.NoError(t, err)
	return id
}

// A removal reads back its token and whether another member connected the
// same Google account, and deleting it twice is no error.
func TestAccountRemovalStorage(t *testing.T) {
	c := newConnectedAccountsTest(t)
	shared, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	_, err = c.insert(t, c.otherMember, alexIdentity, "refresh-2")
	require.NoError(t, err)
	alone, err := c.insert(t, c.member, blairIdentity, "refresh-3")
	require.NoError(t, err)
	keyID, ciphertext := c.storedCiphertext(t, alone.ID)
	sharedID, aloneID := c.keepRemoval(t, shared.ID), c.keepRemoval(t, alone.ID)

	sharedRemoval, err := c.db.ReadAccountRemoval(t.Context(), sharedID)
	require.NoError(t, err)
	aloneRemoval, err := c.db.ReadAccountRemoval(t.Context(), aloneID)
	require.NoError(t, err)

	assert.True(t, sharedRemoval.Shared)
	assert.Equal(t, connectedaccount.Removal{
		UserID: memberid.From(c.member), AccountID: alone.ID,
		Credential: connectedaccount.Credential{KeyID: keyID, Ciphertext: ciphertext},
	}, aloneRemoval)
	for range 2 {
		require.NoError(t, c.db.DeleteAccountRemoval(t.Context(), aloneID))
	}
	_, err = c.db.ReadAccountRemoval(t.Context(), aloneID)
	require.ErrorIs(t, err, connectedaccount.ErrNotFound)
}

// insertConnectingSession adds a session for userID and returns its public
// ID.
func insertConnectingSession(t *testing.T, conn *pgx.Conn, userID int64) uuid.UUID {
	t.Helper()
	token := sha256.Sum256([]byte(uuid.New().String()))
	var id uuid.UUID
	require.NoError(t, conn.QueryRow(t.Context(),
		"INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at) VALUES ($1, $2, now(), now(), now() + interval '1 day') RETURNING id",
		token[:], userID).Scan(&id))
	return id
}

// countConnectStates returns how many connect states are saved.
func countConnectStates(t *testing.T, conn *pgx.Conn) int64 {
	t.Helper()
	var count int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM connect_states").Scan(&count))
	return count
}

// missingAccountID is the ID of no connected account: IDs start at 1.
const missingAccountID int64 = -1

// newConnectState returns a state for userID's session, reconnecting
// accountID unless it is 0.
func newConnectState(userID int64, session uuid.UUID, accountID int64) connectedaccount.ConnectState {
	now := microtime.Now().UTC()
	return connectedaccount.ConnectState{
		StateHash:    sha256.Sum256([]byte(uuid.New().String())),
		UserID:       memberid.From(userID),
		SessionID:    session,
		AccountID:    accountID,
		CodeVerifier: sensitive.NewText("verifier-1"),
		CreatedAt:    now,
		ExpiresAt:    now.Add(time.Hour),
	}
}

// newStateOf returns what a start decides of state: all but its member,
// session, and account, which the start names to storage itself.
func newStateOf(state connectedaccount.ConnectState) connectedaccount.NewConnectState {
	return connectedaccount.NewConnectState{
		StateHash:    state.StateHash,
		CodeVerifier: state.CodeVerifier,
		CreatedAt:    state.CreatedAt,
		ExpiresAt:    state.ExpiresAt,
	}
}

// saveConnectState saves state as a start of its user that the throttle
// lets through.
func saveConnectState(t *testing.T, db *DB, state connectedaccount.ConnectState) error {
	t.Helper()
	return db.InsertConnectState(t.Context(), state.UserID, state.SessionID, state.AccountID, func([]time.Time) (connectedaccount.NewConnectState, error) {
		return newStateOf(state), nil
	})
}

func TestConnectStateStorage(t *testing.T) {
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	state := newConnectState(member, insertConnectingSession(t, conn, member), 0)
	require.NoError(t, saveConnectState(t, db, state))

	taken, err := db.DeleteConnectState(t.Context(), state.StateHash)
	require.NoError(t, err)

	assert.Equal(t, state, taken)
}

// A callback taking a state another callback is taking waits for it, then
// finds the state gone: a state is taken once.
func TestConnectStateTakeWaits(t *testing.T) {
	// Given a callback that has deleted the state and not committed,
	// imitating DeleteConnectState's delete.
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	state := newConnectState(member, insertConnectingSession(t, conn, member), 0)
	require.NoError(t, saveConnectState(t, db, state))
	first, err := db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = first.Rollback(context.Background()) })
	_, err = first.Exec(t.Context(), "DELETE FROM connect_states WHERE state_hash = $1", state.StateHash[:])
	require.NoError(t, err)

	// When a second callback takes it meanwhile, and the first commits.
	second := postgrestest.Blocked(t, conn, func() error {
		_, err := db.DeleteConnectState(t.Context(), state.StateHash)
		return err
	}, "the second callback waits for the first")
	require.NoError(t, first.Commit(t.Context()))

	// Then the second finds no state.
	require.ErrorIs(t, postgrestest.Receive(t, second), connectedaccount.ErrStateInvalid)
}

func TestConnectStateReconnect(t *testing.T) {
	c := newConnectedAccountsTest(t)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	state := newConnectState(c.member, insertConnectingSession(t, c.conn, c.member), account.ID)
	require.NoError(t, saveConnectState(t, c.db, state))

	taken, err := c.db.DeleteConnectState(t.Context(), state.StateHash)
	require.NoError(t, err)

	assert.Equal(t, account.ID, taken.AccountID)
}

// Signing out, or disconnecting the account a state reconnects, ends the
// flow: the state goes with the row it names.
func TestConnectStateDeletedWithItsRows(t *testing.T) {
	// Given a state for a new account in one session, and one reconnecting
	// an account in another.
	c := newConnectedAccountsTest(t)
	session := insertConnectingSession(t, c.conn, c.member)
	account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	require.NoError(t, saveConnectState(t, c.db, newConnectState(c.member, session, 0)))
	require.NoError(t, saveConnectState(t, c.db, newConnectState(c.member, insertConnectingSession(t, c.conn, c.member), account.ID)))

	// When the first session signs out and the account is disconnected.
	_, err = c.conn.Exec(t.Context(), "DELETE FROM sessions WHERE id = $1", session)
	require.NoError(t, err)
	_, err = c.db.DeleteConnectedAccount(t.Context(), memberid.From(c.member), account.ID)
	require.NoError(t, err)

	// Then both states are gone.
	assert.Equal(t, int64(0), countConnectStates(t, c.conn))
}

// The start sees when each of the user's states was created, and no other
// user's.
func TestConnectStateTimes(t *testing.T) {
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	other := insertConnectingMember(t, conn, "other@example.com")
	session := insertConnectingSession(t, conn, member)
	first := newConnectState(member, session, 0)
	require.NoError(t, saveConnectState(t, db, first))
	require.NoError(t, saveConnectState(t, db, newConnectState(other, insertConnectingSession(t, conn, other), 0)))

	var seen []time.Time
	err := db.InsertConnectState(t.Context(), memberid.From(member), session, 0, func(started []time.Time) (connectedaccount.NewConnectState, error) {
		seen = started
		return newStateOf(newConnectState(member, session, 0)), nil
	})
	require.NoError(t, err)

	require.Len(t, seen, 1, "only the member's own states")
	assert.True(t, first.CreatedAt.Equal(seen[0]))
}

// A start during another start of the member waits for it, and counts
// its state: with room for one, the second is refused.
func TestConnectStateStartsCounted(t *testing.T) {
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	session := insertConnectingSession(t, conn, member)
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		return db.InsertConnectState(t.Context(), memberid.From(member), session, 0, func([]time.Time) (connectedaccount.NewConnectState, error) {
			return newStateOf(newConnectState(member, session, 0)), pause()
		})
	})

	refused := errors.New("no room")
	second := postgrestest.Blocked(t, conn, func() error {
		return db.InsertConnectState(t.Context(), memberid.From(member), session, 0, func(started []time.Time) (connectedaccount.NewConnectState, error) {
			if len(started) > 0 {
				return connectedaccount.NewConnectState{}, refused
			}
			return newStateOf(newConnectState(member, session, 0)), nil
		})
	}, "the second start waits for the first")
	require.NoError(t, finish())

	require.ErrorIs(t, postgrestest.Receive(t, second), refused)
	assert.Equal(t, int64(1), countConnectStates(t, conn))
}

// A deactivated or missing member starts nothing, and is refused as such
// before the start's session and account are looked up: here it has
// neither.
func TestConnectStateDeactivated(t *testing.T) {
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	_, err := conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", member)
	require.NoError(t, err)

	for _, userID := range []int64{member, missingUserID} {
		err := saveConnectState(t, db, newConnectState(userID, uuid.New(), missingAccountID))

		require.ErrorIs(t, err, connectedaccount.ErrDeactivated)
	}
}

// A start is refused for its ended session before its account is looked up:
// here it has neither.
func TestConnectStateSessionEndedFirst(t *testing.T) {
	// Given a member with no session and no account.
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")

	// When a start names one of each.
	err := saveConnectState(t, db, newConnectState(member, uuid.New(), missingAccountID))

	// Then it is refused as the end of the session.
	require.ErrorIs(t, err, connectedaccount.ErrSessionEnded)
}

// The cleanup deletes states that expired by its cutoff, up to its limit.
func TestConnectStateCleanup(t *testing.T) {
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	session := insertConnectingSession(t, conn, member)
	cutoff := microtime.Now().UTC()
	for _, expiresAt := range []time.Time{cutoff.Add(-2 * time.Hour), cutoff.Add(-time.Hour), cutoff, cutoff.Add(time.Second)} {
		state := newConnectState(member, session, 0)
		state.ExpiresAt = expiresAt
		require.NoError(t, saveConnectState(t, db, state))
	}

	deleted, err := db.DeleteExpiredConnectStates(t.Context(), cutoff, 2)
	require.NoError(t, err)
	assert.Equal(t, 2, deleted)

	deleted, err = db.DeleteExpiredConnectStates(t.Context(), cutoff, 2)
	require.NoError(t, err)
	assert.Equal(t, 1, deleted, "the state expiring at the cutoff")
	assert.Equal(t, int64(1), countConnectStates(t, conn))
}

// The cleanup leaves an expired state that a sign-out in progress is
// deleting with its session, and does not wait for it.
func TestConnectStateCleanupSkipsHeld(t *testing.T) {
	// Given two expired states, one of them in a session a sign-out is
	// deleting.
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	signingOut := insertConnectingSession(t, conn, member)
	cutoff := microtime.Now().UTC()
	for _, session := range []uuid.UUID{signingOut, insertConnectingSession(t, conn, member)} {
		state := newConnectState(member, session, 0)
		state.ExpiresAt = cutoff.Add(-time.Hour)
		require.NoError(t, saveConnectState(t, db, state))
	}
	signOut, err := db.pool.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = signOut.Rollback(context.Background()) })
	_, err = signOut.Exec(t.Context(), "DELETE FROM sessions WHERE id = $1", signingOut)
	require.NoError(t, err)

	// When the cleanup runs meanwhile.
	var deleted int
	err = postgrestest.NotBlocked(t, conn, func() (err error) {
		deleted, err = db.DeleteExpiredConnectStates(t.Context(), cutoff, 10)
		return err
	}, "the cleanup waited for the sign-out")

	// Then it deletes only the other state.
	require.NoError(t, err)
	assert.Equal(t, 1, deleted)
}

// A start that holds its session makes a sign-out wait, which then deletes
// the state saved meanwhile with the session; a start during a sign-out
// waits for it and is refused as the end of the session.
func TestConnectStateWaitsForSession(t *testing.T) {
	t.Run("start first", func(t *testing.T) {
		// Given a start paused before it saves its state.
		db, conn := setupStorage(t)
		member := insertConnectingMember(t, conn, "member@example.com")
		session := insertConnectingSession(t, conn, member)
		state := newConnectState(member, session, 0)
		finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
			return db.InsertConnectState(t.Context(), state.UserID, state.SessionID, state.AccountID, func([]time.Time) (connectedaccount.NewConnectState, error) {
				return newStateOf(state), pause()
			})
		})

		// When the session is signed out meanwhile, and the start ends.
		signedOut := postgrestest.Blocked(t, conn, func() error {
			_, err := db.pool.Exec(t.Context(), "DELETE FROM sessions WHERE id = $1", session)
			return err
		}, "the sign-out waits for the start")
		require.NoError(t, finish())
		require.NoError(t, postgrestest.Receive(t, signedOut))

		// Then the state went with its session.
		assert.Equal(t, int64(0), countConnectStates(t, conn))
	})

	t.Run("sign-out first", func(t *testing.T) {
		// Given a sign-out that has deleted the session and not committed.
		db, conn := setupStorage(t)
		member := insertConnectingMember(t, conn, "member@example.com")
		session := insertConnectingSession(t, conn, member)
		signOut, err := db.pool.Begin(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { _ = signOut.Rollback(context.Background()) })
		_, err = signOut.Exec(t.Context(), "DELETE FROM sessions WHERE id = $1", session)
		require.NoError(t, err)

		// When the session starts a connect meanwhile, and the sign-out
		// commits.
		started := postgrestest.Blocked(t, conn, func() error {
			return saveConnectState(t, db, newConnectState(member, session, 0))
		}, "the start waits for the sign-out")
		require.NoError(t, signOut.Commit(t.Context()))

		// Then the start is refused.
		require.ErrorIs(t, postgrestest.Receive(t, started), connectedaccount.ErrSessionEnded)
	})
}

// A reconnect's start that holds its account makes a disconnect wait,
// which then deletes the state saved meanwhile with the account; a start
// during a disconnect waits for it and finds no account.
func TestConnectStateWaitsForAccount(t *testing.T) {
	t.Run("start first", func(t *testing.T) {
		// Given a reconnect's start paused before it saves its state.
		c := newConnectedAccountsTest(t)
		account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
		require.NoError(t, err)
		session := insertConnectingSession(t, c.conn, c.member)
		state := newConnectState(c.member, session, account.ID)
		finish := postgrestest.HoldInCallback(t, c.conn, func(pause func() error) error {
			return c.db.InsertConnectState(t.Context(), state.UserID, state.SessionID, state.AccountID, func([]time.Time) (connectedaccount.NewConnectState, error) {
				return newStateOf(state), pause()
			})
		})

		// When the account is disconnected meanwhile, and the start ends.
		disconnected := postgrestest.Blocked(t, c.conn, func() error {
			_, err := c.db.DeleteConnectedAccount(t.Context(), memberid.From(c.member), account.ID)
			return err
		}, "the disconnect waits for the start")
		require.NoError(t, finish())
		require.NoError(t, postgrestest.Receive(t, disconnected))

		// Then the state went with its account.
		assert.Equal(t, int64(0), countConnectStates(t, c.conn))
	})

	t.Run("disconnect first", func(t *testing.T) {
		// Given a disconnect that has deleted the account and not
		// committed, imitating DeleteConnectedAccount's delete.
		c := newConnectedAccountsTest(t)
		account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
		require.NoError(t, err)
		session := insertConnectingSession(t, c.conn, c.member)
		disconnect, err := c.db.pool.Begin(t.Context())
		require.NoError(t, err)
		t.Cleanup(func() { _ = disconnect.Rollback(context.Background()) })
		_, err = disconnect.Exec(t.Context(), "DELETE FROM connected_accounts WHERE id = $1", account.ID)
		require.NoError(t, err)

		// When the member starts a reconnect meanwhile, and the disconnect
		// commits.
		started := postgrestest.Blocked(t, c.conn, func() error {
			return saveConnectState(t, c.db, newConnectState(c.member, session, account.ID))
		}, "the start waits for the disconnect")
		require.NoError(t, disconnect.Commit(t.Context()))

		// Then the start finds no account.
		require.ErrorIs(t, postgrestest.Receive(t, started), connectedaccount.ErrNotFound)
	})
}

// A start cancelled while it waits for its session or its account returns
// the cancellation, not that the row is gone, and saves nothing.
func TestConnectStateCancelledWhileWaiting(t *testing.T) {
	for name, hold := range map[string]string{
		"session held": "SELECT id FROM sessions WHERE user_id = $1 FOR UPDATE",
		"account held": "SELECT id FROM connected_accounts WHERE user_id = $1 FOR UPDATE",
	} {
		t.Run(name, func(t *testing.T) {
			// Given a reconnect's start that waits for the held row.
			c := newConnectedAccountsTest(t)
			account, err := c.insert(t, c.member, alexIdentity, "refresh-1")
			require.NoError(t, err)
			state := newConnectState(c.member, insertConnectingSession(t, c.conn, c.member), account.ID)
			holder, err := c.db.pool.Begin(t.Context())
			require.NoError(t, err)
			t.Cleanup(func() { _ = holder.Rollback(context.Background()) })
			_, err = holder.Exec(t.Context(), hold, c.member)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			started := postgrestest.Blocked(t, c.conn, func() error {
				return c.db.InsertConnectState(ctx, state.UserID, state.SessionID, state.AccountID, func([]time.Time) (connectedaccount.NewConnectState, error) {
					return newStateOf(state), nil
				})
			}, "the start waits for the held row")

			// When it is cancelled.
			cancel()

			// Then it returns the cancellation, and saves nothing.
			require.ErrorIs(t, postgrestest.Receive(t, started), context.Canceled)
			assert.Equal(t, int64(0), countConnectStates(t, c.conn))
		})
	}
}
