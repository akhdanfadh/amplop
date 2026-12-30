package identityjobs

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// clientStack returns a connection to a migrated database with an
// administrator, admin@example.com, for checks, and the database's URL. The
// connection closes when the test ends.
func clientStack(t *testing.T) (*pgx.Conn, string) {
	t.Helper()

	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	_, err = conn.Exec(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now())")
	require.NoError(t, err)
	return conn, url
}

// cancelAfterRead is a recovery's storage that ends the recovery's context once
// the account is read, and notes whether the recovery still went to its write.
type cancelAfterRead struct {
	recovery.Storage
	cancel context.CancelFunc
	wrote  bool
}

func (s *cancelAfterRead) ReadCredentials(ctx context.Context, email string) (account.Credentials, error) {
	credentials, err := s.Storage.ReadCredentials(ctx, email)
	s.cancel()
	return credentials, err
}

func (s *cancelAfterRead) UpdateRecovery(ctx context.Context, userID memberid.ID, options recovery.Options, update func(account.User) (recovery.Change, error)) (*recovery.RemovedSystemEmail, error) {
	s.wrote = true
	return s.Storage.UpdateRecovery(ctx, userID, options, update)
}

// A recovery cancelled before it hashes the new password stops there and
// changes nothing.
func TestClientRecoveryCancelledBeforeHash(t *testing.T) {
	// Given a recovery whose context ends once it has read the account.
	conn, url := clientStack(t)
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	pool, err := postgres.Open(t.Context(), databaseSettings(url), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	storage := &cancelAfterRead{Storage: identitystore.New(pool, NewClient(kit)), cancel: cancel}

	// When
	removed, err := recovery.NewCommand(storage, passwordhash.NewBudget(0), microtime.Now).Recover(ctx, "admin@example.com", sensitive.NewText("a new recovery password"), recovery.Options{})

	// Then
	require.ErrorIs(t, err, context.Canceled)
	assert.Nil(t, removed)
	assert.False(t, storage.wrote, "the recovery went on without a new password hash")
	var hash string
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT password_hash FROM users").Scan(&hash))
	assert.Equal(t, "unused", hash)
}

// Cancelling a recovery stops an enqueue waiting on a lock, which DBOS
// alone would not, so the recovery rolls back and its database closes.
func TestClientRecoveryCancelled(t *testing.T) {
	// Given a recovery whose enqueue waits for a lock held elsewhere, on a
	// pool of its own the test closes.
	conn, url := clientStack(t)
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(url), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	client := NewClient(kit)
	pool, err := postgres.Open(t.Context(), databaseSettings(url), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	db := identitystore.New(pool, client)
	observer, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	t.Cleanup(func() { observer.Close(context.Background()) })
	lock, err := conn.Begin(t.Context())
	require.NoError(t, err)
	t.Cleanup(func() { _ = lock.Rollback(context.Background()) })
	_, err = lock.Exec(t.Context(), "LOCK TABLE dbos.workflow_status IN ACCESS EXCLUSIVE MODE")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := postgrestest.Blocked(t, observer, func() error {
		_, err := recovery.NewCommand(db, passwordhash.NewBudget(0), microtime.Now).Recover(ctx, "admin@example.com", sensitive.NewText("a new recovery password"), recovery.Options{})
		return err
	}, "the recovery did not wait for the workflow table")

	// When the recovery is cancelled.
	cancel()

	// Then it fails at once, changing nothing, and the database closes.
	// Canceled, not any error: PostgreSQL's own lock timeout would also end
	// a recovery that ignored the cancel.
	require.ErrorIs(t, postgrestest.Receive(t, done, "the recovery still waits for the lock"), context.Canceled)
	closed := make(chan struct{})
	go func() { pool.Close(); close(closed) }()
	postgrestest.Receive(t, closed, "closing the database still waits for the enqueue")
	require.NoError(t, lock.Rollback(t.Context()))
	var events int
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM audit_events").Scan(&events))
	assert.Zero(t, events, "the recovery rolled back")
}
