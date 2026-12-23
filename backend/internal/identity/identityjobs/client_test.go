package identityjobs

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/identitystore"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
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
		err := recovery.NewCommand(db, passwordhash.NewBudget(0), microtime.Now).Recover(ctx, "admin@example.com", sensitive.NewText("a new recovery password"))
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
