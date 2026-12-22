package identitystore

import (
	"crypto/sha256"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

func sessionStorage(t *testing.T) (*DB, session.State) {
	t.Helper()
	db, _ := setupStorage(t)
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(setupTestHash), CreatedAt: fixtureTime}, nil
	})
	require.NoError(t, err)
	created := time.Date(2020, time.January, 1, 12, 0, 0, 0, time.UTC)
	return db, session.State{
		TokenHash: sha256.Sum256([]byte("test-only-session-secret")), UserID: user.ID,
		CreatedAt: created, LastUsedAt: created, ExpiresAt: created.Add(30 * 24 * time.Hour),
	}
}

// sessionOf returns a live session of member, just signed in to at
// [fixtureTime], whose cookie holds secret.
func sessionOf(member int64, secret string) session.State {
	return session.State{TokenHash: sha256.Sum256([]byte(secret)), UserID: memberid.From(member), CreatedAt: fixtureTime, LastUsedAt: fixtureTime, ExpiresAt: fixtureTime.Add(time.Hour)}
}

// insertSession saves state as a sign-in would, for a test that needs a
// session row without signing in.
func insertSession(t *testing.T, pool *pgxpool.Pool, state session.State) {
	t.Helper()
	require.NoError(t, sqlc.New(pool).InsertSession(t.Context(), insertSessionParams(state)))
}

// readSession omits the storage-assigned ID, so a read row equals the
// state it was inserted from.
func readSession(t *testing.T, db *DB, hash [sha256.Size]byte) session.State {
	t.Helper()
	var state session.State
	err := db.UpdateSession(t.Context(), hash, func(stored session.State) (session.Change, error) {
		state = stored
		return session.Change{Action: session.Keep}, nil
	})
	require.NoError(t, err)
	require.NotEqual(t, uuid.Nil(), state.ID)
	state.ID = uuid.Nil()
	return state
}

func TestSessionConcurrentTouch(t *testing.T) {
	const requests = 12
	db, state := sessionStorage(t)
	insertSession(t, db.pool, state)
	now := state.LastUsedAt.Add(time.Hour)
	var touches atomic.Int32
	start := make(chan struct{})
	errs := make(chan error, requests)
	var group sync.WaitGroup
	for range requests {
		group.Go(func() {
			<-start
			errs <- db.UpdateSession(t.Context(), state.TokenHash, func(stored session.State) (session.Change, error) {
				if now.Sub(stored.LastUsedAt) < time.Hour {
					return session.Change{Action: session.Keep}, nil
				}
				touches.Add(1)
				return session.Change{Action: session.Touch, LastUsedAt: now}, nil
			})
		})
	}
	close(start)
	waitFor(t, &group, "a session update did not finish")
	close(errs)
	for err := range errs {
		require.NoError(t, err)
	}

	assert.Equal(t, int32(1), touches.Load())
	state.LastUsedAt = now
	assert.Equal(t, state, readSession(t, db, state.TokenHash))
}

// Ending the other sessions locks the member before any session, as a
// finished enrollment does before it replaces them all: with the two in
// opposite orders, each would wait for a row the other holds.
func TestDeleteUserOtherSessionsLockOrder(t *testing.T) {
	// Given a member with two sessions, and a transaction that holds the
	// member's row, then the session to end.
	f := newMemberAccounts(t)
	kept, other := sessionOf(f.member, "kept"), sessionOf(f.member, "other")
	insertSession(t, f.db.pool, kept)
	insertSession(t, f.db.pool, other)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE id = $1 FOR UPDATE", f.member)
	require.NoError(t, err)
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM sessions WHERE token_hash = $1 FOR UPDATE", other.TokenHash[:])
	require.NoError(t, err)

	// When the other sessions are ended, and the holder replaces them all.
	ended := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.DeleteUserOtherSessions(t.Context(), kept.UserID, kept.TokenHash, func(session.State) error { return nil })
		return err
	}, "ending the other sessions did not wait for the member's row")
	_, err = holder.Exec(t.Context(), "DELETE FROM sessions WHERE user_id = $1", f.member)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))

	// Then it finds its own session gone, with no deadlock.
	require.ErrorIs(t, postgrestest.Receive(t, ended, "ending the other sessions did not end"), session.ErrNotFound)
}

func TestSessionDevicesMigration(t *testing.T) {
	// Version 10 is the one before 00011_add_session_devices.sql.
	const beforeDevices = 10
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	err = postgres.DownTo(t.Context(), databaseSettings(url), beforeDevices)
	require.NoError(t, err)
	var userID int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('a@example.com', 'unused', 'member', now()) RETURNING id").Scan(&userID))
	_, err = conn.Exec(t.Context(), `INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at)
		VALUES ('\x01', $1, now(), now(), now() + interval '1 day')`, userID)
	require.NoError(t, err)

	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)

	var noAgent, noAddr bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT user_agent IS NULL, signed_in_from IS NULL FROM sessions").Scan(&noAgent, &noAddr))
	assert.True(t, noAgent, "existing rows keep no details")
	assert.True(t, noAddr)

	err = postgres.DownTo(t.Context(), databaseSettings(url), beforeDevices)
	require.NoError(t, err)
	var columns int
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'sessions' AND column_name IN ('user_agent', 'signed_in_from')`).Scan(&columns))
	assert.Zero(t, columns)
}

func TestSessionIDsMigration(t *testing.T) {
	// Version 11 is the one before 00012_add_session_ids.sql.
	const beforeIDs = 11
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	err = postgres.DownTo(t.Context(), databaseSettings(url), beforeIDs)
	require.NoError(t, err)
	var userID int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('a@example.com', 'unused', 'member', now()) RETURNING id").Scan(&userID))
	_, err = conn.Exec(t.Context(), `INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at)
		VALUES ('\x01', $1, now(), now(), now() + interval '1 day'), ('\x02', $1, now(), now(), now() + interval '1 day')`, userID)
	require.NoError(t, err)

	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)

	rows, err := conn.Query(t.Context(), "SELECT id FROM sessions ORDER BY id")
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	require.NoError(t, err)
	require.Len(t, ids, 2)
	assert.NotContains(t, ids, uuid.Nil())
	assert.NotEqual(t, ids[0], ids[1], "each existing row gets its own ID")

	err = postgres.DownTo(t.Context(), databaseSettings(url), beforeIDs)
	require.NoError(t, err)
	var columns int
	require.NoError(t, conn.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.columns
		WHERE table_name = 'sessions' AND column_name = 'id'`).Scan(&columns))
	assert.Zero(t, columns)
}
