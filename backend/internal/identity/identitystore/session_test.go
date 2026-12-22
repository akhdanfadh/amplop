package identitystore

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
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
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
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

func TestSessionStorage(t *testing.T) {
	db, state := sessionStorage(t)

	require.NoError(t, db.InsertSession(t.Context(), state))
	assert.Equal(t, state, readSession(t, db, state.TokenHash))

	touched := state.LastUsedAt.Add(time.Hour)
	err := db.UpdateSession(t.Context(), state.TokenHash, func(session.State) (session.Change, error) {
		return session.Change{Action: session.Touch, LastUsedAt: touched}, nil
	})
	require.NoError(t, err)
	state.LastUsedAt = touched
	assert.Equal(t, state, readSession(t, db, state.TokenHash))

	require.NoError(t, db.DeleteSession(t.Context(), state.TokenHash))
	require.NoError(t, db.DeleteSession(t.Context(), state.TokenHash))
	err = db.UpdateSession(t.Context(), state.TokenHash, func(session.State) (session.Change, error) {
		t.Error("missing session reached update")
		return session.Change{}, nil
	})
	require.ErrorIs(t, err, session.ErrNotFound)
}

func TestSessionUpdateRollback(t *testing.T) {
	db, state := sessionStorage(t)
	require.NoError(t, db.InsertSession(t.Context(), state))
	rejected := errors.New("update rejected")
	err := db.UpdateSession(t.Context(), state.TokenHash, func(session.State) (session.Change, error) {
		return session.Change{Action: session.Delete}, rejected
	})
	require.ErrorIs(t, err, rejected)
	assert.Equal(t, state, readSession(t, db, state.TokenHash))

	err = db.UpdateSession(t.Context(), state.TokenHash, func(session.State) (session.Change, error) {
		return session.Change{Action: session.Action(-1)}, nil
	})
	require.EqualError(t, err, "invalid session action")
	assert.Equal(t, state, readSession(t, db, state.TokenHash))
}

func TestSessionExpiredDecision(t *testing.T) {
	db, state := sessionStorage(t)
	require.NoError(t, db.InsertSession(t.Context(), state))
	called := false

	err := db.UpdateSession(t.Context(), state.TokenHash, func(stored session.State) (session.Change, error) {
		called = true
		// Expired rows still reach the Go rule; SQL must not filter them out.
		assert.Equal(t, state.ExpiresAt, stored.ExpiresAt)
		return session.Change{Action: session.Delete}, nil
	})
	require.NoError(t, err)
	assert.True(t, called)
	err = db.UpdateSession(t.Context(), state.TokenHash, func(session.State) (session.Change, error) {
		t.Error("deleted session reached update")
		return session.Change{}, nil
	})
	require.ErrorIs(t, err, session.ErrNotFound)
}

func TestSessionConcurrentTouch(t *testing.T) {
	const requests = 12
	db, state := sessionStorage(t)
	require.NoError(t, db.InsertSession(t.Context(), state))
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

func TestSessionInsertConstraints(t *testing.T) {
	const duplicateKey = "23505"
	const foreignKey = "23503"
	db, state := sessionStorage(t)
	require.NoError(t, db.InsertSession(t.Context(), state))

	err := db.InsertSession(t.Context(), state)
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, duplicateKey, pgErr.Code)

	state.TokenHash = sha256.Sum256([]byte("another-test-secret"))
	state.UserID = memberid.From(-1)
	err = db.InsertSession(t.Context(), state)
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, foreignKey, pgErr.Code)
}

func TestSessionsMigrationDown(t *testing.T) {
	const beforeSessions = 2
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	err = postgres.DownTo(t.Context(), databaseSettings(url), beforeSessions)
	require.NoError(t, err)
	var sessions, users bool
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT to_regclass('public.sessions') IS NOT NULL, to_regclass('public.users') IS NOT NULL").Scan(&sessions, &users))
	assert.False(t, sessions)
	assert.True(t, users)

	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT to_regclass('public.sessions') IS NOT NULL").Scan(&sessions))
	assert.True(t, sessions)
}

func TestSessionDeviceStorage(t *testing.T) {
	db, state := sessionStorage(t)
	withDevice := state
	withDevice.Device = session.Device{UserAgent: "Mozilla/5.0 Firefox/131.0", Addr: netip.MustParseAddr("2001:db8::1")}
	withoutDevice := state
	withoutDevice.TokenHash = sha256.Sum256([]byte("no device"))

	for _, row := range []session.State{withDevice, withoutDevice} {
		require.NoError(t, db.InsertSession(t.Context(), row))
	}

	assert.Equal(t, withDevice, readSession(t, db, withDevice.TokenHash))
	assert.Equal(t, withoutDevice, readSession(t, db, withoutDevice.TokenHash))
	var agents, addrs int
	require.NoError(t, db.pool.QueryRow(t.Context(), "SELECT count(user_agent), count(signed_in_from) FROM sessions").Scan(&agents, &addrs))
	assert.Equal(t, 1, agents, "an empty User-Agent is stored as NULL")
	assert.Equal(t, 1, addrs, "an unknown address is stored as NULL")

	_, err := db.pool.Exec(t.Context(), `INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at, user_agent)
		VALUES ('\x01', $1, now(), now(), now() + interval '1 day', '')`, state.UserID.Int64())
	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, checkViolation, pgErr.Code, "empty User-Agent")
}

// currentCookie is the base64url encoding of 32 zero bytes, the secret of
// [userSessions]' current session.
var currentCookie = base64.RawURLEncoding.EncodeToString(make([]byte, 32))

// userSessions holds user A's current, other, and expired sessions, and user
// B's session, all inserted through [DB.InsertSession].
type userSessions struct {
	db                               *DB
	current, other, expired, foreign session.State
}

func newUserSessions(t *testing.T) userSessions {
	t.Helper()
	db, state := sessionStorage(t)
	var otherUser int64
	require.NoError(t, db.pool.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('other@example.com', 'unused', 'member', now()) RETURNING id").Scan(&otherUser))

	now := microtime.Now().UTC()
	f := userSessions{db: db, current: state}
	f.current.TokenHash = sha256.Sum256(make([]byte, 32))
	f.current.CreatedAt, f.current.LastUsedAt, f.current.ExpiresAt = now.Add(-2*time.Hour), now.Add(-2*time.Hour), now.Add(29*24*time.Hour)
	f.other, f.expired, f.foreign = f.current, f.current, f.current
	f.other.TokenHash = sha256.Sum256([]byte("other"))
	f.other.CreatedAt, f.other.LastUsedAt = now.Add(-time.Hour), now.Add(-time.Hour)
	f.other.Device = session.Device{UserAgent: "Mozilla/5.0 (X11; Linux x86_64; rv:131.0) Gecko/20100101 Firefox/131.0", Addr: netip.MustParseAddr("192.0.2.9")}
	f.expired.TokenHash = sha256.Sum256([]byte("expired"))
	f.expired.LastUsedAt = now.Add(-8 * 24 * time.Hour)
	f.foreign.TokenHash, f.foreign.UserID = sha256.Sum256([]byte("foreign")), memberid.From(otherUser)
	for _, row := range []*session.State{&f.current, &f.other, &f.expired, &f.foreign} {
		*row = f.insert(t, *row)
	}
	return f
}

// insert stores state and returns it with the ID storage assigned.
func (f userSessions) insert(t *testing.T, state session.State) session.State {
	t.Helper()
	require.NoError(t, f.db.InsertSession(t.Context(), state))
	require.NoError(t, f.db.pool.QueryRow(t.Context(), "SELECT id FROM sessions WHERE token_hash = $1", state.TokenHash[:]).Scan(&state.ID))
	return state
}

// ids lists the user's stored session IDs.
func (f userSessions) ids(t *testing.T, userID int64) []uuid.UUID {
	t.Helper()
	rows, err := f.db.ReadUserSessions(t.Context(), memberid.From(userID))
	require.NoError(t, err)
	ids := make([]uuid.UUID, 0, len(rows))
	for _, row := range rows {
		ids = append(ids, row.ID)
	}
	return ids
}

func TestReadUserSessions(t *testing.T) {
	f := newUserSessions(t)

	rows, err := f.db.ReadUserSessions(t.Context(), f.current.UserID)

	require.NoError(t, err)
	// current and expired signed in at the same time; the higher ID comes first.
	tied := []session.State{f.current, f.expired}
	if f.current.ID.Compare(f.expired.ID) < 0 {
		tied = []session.State{f.expired, f.current}
	}
	assert.Equal(t, append([]session.State{f.other}, tied...), rows, "newest sign-in first, expired rows included")
	missing, err := f.db.ReadUserSessions(t.Context(), memberid.From(-1))
	require.NoError(t, err)
	assert.Empty(t, missing)
}

func TestListPersistence(t *testing.T) {
	f := newUserSessions(t)
	service := session.NewService(f.db, nil, nil, microtime.Now)
	current, err := service.Current(t.Context(), sensitive.NewText(currentCookie))
	require.NoError(t, err)

	listed, err := service.List(t.Context(), current)

	require.NoError(t, err)
	require.Len(t, listed, 2, "the expired session is hidden")
	assert.Equal(t, session.Listed{
		ID: f.other.ID, Browser: "Firefox", OS: "Linux", SignedInFrom: f.other.Device.Addr,
		CreatedAt: f.other.CreatedAt, LastUsedAt: f.other.LastUsedAt,
	}, listed[0])
	assert.Equal(t, f.current.ID, listed[1].ID)
	assert.True(t, listed[1].Current)
	assert.Empty(t, listed[1].Browser, "a session without details is an unknown browser")
	assert.ElementsMatch(t, []uuid.UUID{f.current.ID, f.other.ID, f.expired.ID}, f.ids(t, f.current.UserID.Int64()), "listing deletes nothing")
}

func TestUpdateUserSession(t *testing.T) {
	f := newUserSessions(t)

	// Another user's ID and a missing ID never reach the callback.
	for _, id := range []uuid.UUID{f.foreign.ID, uuid.New()} {
		err := f.db.UpdateUserSession(t.Context(), f.current.UserID, id, func(session.State) (session.Change, error) {
			t.Error("another user's or a missing session reached update")
			return session.Change{Action: session.Delete}, nil
		})
		require.ErrorIs(t, err, session.ErrNotFound)
	}

	err := f.db.UpdateUserSession(t.Context(), f.current.UserID, f.other.ID, func(stored session.State) (session.Change, error) {
		assert.Equal(t, f.other, stored)
		return session.Change{Action: session.Delete}, nil
	})

	require.NoError(t, err)
	assert.ElementsMatch(t, []uuid.UUID{f.current.ID, f.expired.ID}, f.ids(t, f.current.UserID.Int64()))
	assert.Equal(t, []uuid.UUID{f.foreign.ID}, f.ids(t, f.foreign.UserID.Int64()))
}

func TestEndPersistence(t *testing.T) {
	f := newUserSessions(t)
	service := session.NewService(f.db, nil, nil, microtime.Now)
	current, err := service.Current(t.Context(), sensitive.NewText(currentCookie))
	require.NoError(t, err)

	// When the user ends sessions one at a time.
	foreign := service.End(t.Context(), current, f.foreign.ID)
	own := service.End(t.Context(), current, f.current.ID)
	expired := service.End(t.Context(), current, f.expired.ID)
	other := service.End(t.Context(), current, f.other.ID)
	again := service.End(t.Context(), current, f.other.ID)

	// Then only the other live session ends, and the expired row is cleared.
	require.ErrorIs(t, foreign, session.ErrNotFound)
	require.ErrorIs(t, own, session.ErrCurrentSession)
	require.ErrorIs(t, expired, session.ErrNotFound)
	require.NoError(t, other)
	require.ErrorIs(t, again, session.ErrNotFound, "ending twice finds nothing")
	assert.Equal(t, []uuid.UUID{f.current.ID}, f.ids(t, f.current.UserID.Int64()))
	assert.Equal(t, []uuid.UUID{f.foreign.ID}, f.ids(t, f.foreign.UserID.Int64()))
}

func TestDeleteUserOtherSessions(t *testing.T) {
	f := newUserSessions(t)

	deleted, err := f.db.DeleteUserOtherSessions(t.Context(), f.current.UserID, f.current.TokenHash, func(kept session.State) error {
		assert.Equal(t, f.current, kept)
		return nil
	})

	require.NoError(t, err)
	assert.ElementsMatch(t, []session.State{f.other, f.expired}, deleted)
	assert.Equal(t, []uuid.UUID{f.current.ID}, f.ids(t, f.current.UserID.Int64()))
	assert.Equal(t, []uuid.UUID{f.foreign.ID}, f.ids(t, f.foreign.UserID.Int64()))
}

func TestDeleteUserOtherSessionsRejected(t *testing.T) {
	f := newUserSessions(t)
	rejected := errors.New("kept session rejected")
	all := []uuid.UUID{f.current.ID, f.other.ID, f.expired.ID}

	deleted, err := f.db.DeleteUserOtherSessions(t.Context(), f.current.UserID, f.current.TokenHash, func(session.State) error {
		return rejected
	})

	require.ErrorIs(t, err, rejected)
	assert.Nil(t, deleted)
	assert.ElementsMatch(t, all, f.ids(t, f.current.UserID.Int64()))

	// A kept session that is missing or another user's deletes nothing.
	for _, c := range []struct {
		userID int64
		keep   [sha256.Size]byte
	}{
		{f.current.UserID.Int64(), sha256.Sum256([]byte("missing"))},
		{f.current.UserID.Int64(), f.foreign.TokenHash},
		{memberid.From(f.foreign.UserID.Int64() + 1000).Int64(), f.current.TokenHash},
	} {
		deleted, err := f.db.DeleteUserOtherSessions(t.Context(), memberid.From(c.userID), c.keep, func(session.State) error {
			t.Error("a missing kept session reached check")
			return nil
		})
		require.ErrorIs(t, err, session.ErrNotFound)
		assert.Nil(t, deleted)
	}
	assert.ElementsMatch(t, all, f.ids(t, f.current.UserID.Int64()))
	assert.Equal(t, []uuid.UUID{f.foreign.ID}, f.ids(t, f.foreign.UserID.Int64()))
}

// TestDeleteUserOtherSessionsLockOrder holds the locks enrollment
// confirmation takes before it replaces every session: the owner, then the
// newest session. Deleting the other sessions must wait for the owner
// instead of locking some rows first and deadlocking.
func TestDeleteUserOtherSessionsLockOrder(t *testing.T) {
	f := newUserSessions(t)
	tx, err := f.db.pool.Begin(t.Context())
	require.NoError(t, err)
	defer tx.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = tx.Exec(t.Context(), "SELECT id FROM users WHERE id = $1 FOR UPDATE", f.current.UserID.Int64())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), "SELECT 1 FROM sessions WHERE token_hash = $1 FOR UPDATE", f.other.TokenHash[:])
	require.NoError(t, err)

	done := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.DeleteUserOtherSessions(t.Context(), f.current.UserID, f.current.TokenHash, func(session.State) error { return nil })
		return err
	})
	_, err = tx.Exec(t.Context(), "DELETE FROM sessions WHERE user_id = $1", f.current.UserID.Int64())
	require.NoError(t, err)
	require.NoError(t, tx.Commit(t.Context()))

	require.ErrorIs(t, <-done, session.ErrNotFound, "the kept session was replaced meanwhile")
}

func TestEndOthersPersistence(t *testing.T) {
	f := newUserSessions(t)
	service := session.NewService(f.db, nil, nil, microtime.Now)
	current, err := service.Current(t.Context(), sensitive.NewText(currentCookie))
	require.NoError(t, err)

	ended, err := service.EndOthers(t.Context(), current)

	require.NoError(t, err)
	assert.Equal(t, 1, ended, "the expired row is deleted but not counted")
	assert.Equal(t, []uuid.UUID{f.current.ID}, f.ids(t, f.current.UserID.Int64()))
	assert.Equal(t, []uuid.UUID{f.foreign.ID}, f.ids(t, f.foreign.UserID.Int64()))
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

// The identity reads whether the account's email is verified.
func TestReadSessionIdentityEmailVerified(t *testing.T) {
	db, state := sessionStorage(t)
	require.NoError(t, db.InsertSession(t.Context(), state))
	before, err := db.ReadSessionIdentity(t.Context(), state.TokenHash)
	require.NoError(t, err)
	_, err = db.pool.Exec(t.Context(), "UPDATE users SET email_verified_at = now() WHERE id = $1", state.UserID.Int64())
	require.NoError(t, err)

	after, err := db.ReadSessionIdentity(t.Context(), state.TokenHash)
	require.NoError(t, err)

	assert.False(t, before.EmailVerified)
	assert.True(t, after.EmailVerified)
}
