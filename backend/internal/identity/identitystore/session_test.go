package identitystore

import (
	"crypto/sha256"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
)

// sessionOf returns a live session, just signed in to at [fixtureTime],
// whose cookie holds secret.
func sessionOf(secret string) session.State {
	return session.State{TokenHash: sha256.Sum256([]byte(secret)), CreatedAt: fixtureTime, LastUsedAt: fixtureTime, ExpiresAt: fixtureTime.Add(time.Hour)}
}

// insertSession saves state for member as a sign-in would, for a test that
// needs a session row without signing in.
func insertSession(t *testing.T, pool *pgxpool.Pool, member memberid.ID, state session.State) {
	t.Helper()
	require.NoError(t, sqlc.New(pool).InsertSession(t.Context(), insertSessionParams(member, state)))
}

// readSession omits the storage-assigned ID, so a read row equals the
// state it was inserted from.
func readSession(t *testing.T, db *DB, hash [sha256.Size]byte) session.State {
	t.Helper()
	identity, err := db.ReadSessionIdentity(t.Context(), hash)
	require.NoError(t, err)
	state := identity.Session
	require.NotEqual(t, uuid.Nil(), state.ID)
	state.ID = uuid.Nil()
	return state
}

// fixtureExpiry are the limits by which a sign-in at [fixtureTime] tells the
// live sessions from the expired ones: the second is session's idleTimeout
// before it.
var fixtureExpiry = session.Expiry{ExpiresBy: fixtureTime, LastUsedBy: fixtureTime.AddDate(0, 0, -7)}

// signInNew signs f's member in at [fixtureTime], whose cookie then holds
// "new", and returns how many live sessions that ended.
func signInNew(t *testing.T, f memberAccounts) (int, error) {
	t.Helper()
	return f.db.StartSignIn(t.Context(), memberid.From(f.member), func(session.SignInState) (session.SignInChange, error) {
		return session.SignInChange{Step: session.SignInStepComplete, Session: sessionOf("new"), Expiry: fixtureExpiry, Cutoff: fixtureTime}, nil
	})
}

// insertConnectState saves a connect state of the member $1 for the session
// with the hash $2.
const insertConnectState = `INSERT INTO connect_states (state_hash, user_id, session_id, code_verifier, created_at, expires_at)
	SELECT sha256('state'), $1, id, 'v', now(), now() FROM sessions WHERE token_hash = $2`

// fillSessions gives member n live sessions, used one second apart, the
// first longest ago, all before fixtureTime.
func fillSessions(t *testing.T, f memberAccounts, n int) {
	t.Helper()
	_, err := f.conn.Exec(t.Context(), `INSERT INTO sessions (token_hash, user_id, created_at, last_used_at, expires_at)
		SELECT sha256(('live' || n)::bytea), $1, $2, $2::timestamptz + n * interval '1 second', $2::timestamptz + interval '30 days' FROM generate_series(1, $3::int) n`,
		f.member, fixtureTime.Add(-time.Hour), n)
	require.NoError(t, err)
}

// Ending the other sessions locks the member before any session, as a
// finished enrollment does before it replaces them all: with the two in
// opposite orders, each would wait for a row the other holds.
func TestDeleteUserOtherSessionsLockOrder(t *testing.T) {
	// Given a member with two sessions, and a transaction that holds the
	// member's row, then the session to end.
	f := newMemberAccounts(t)
	kept, other := sessionOf("kept"), sessionOf("other")
	insertSession(t, f.db.pool, memberid.From(f.member), kept)
	insertSession(t, f.db.pool, memberid.From(f.member), other)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE id = $1 FOR UPDATE", f.member)
	require.NoError(t, err)
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM sessions WHERE token_hash = $1 FOR UPDATE", other.TokenHash[:])
	require.NoError(t, err)

	// When the other sessions are ended, and the holder replaces them all.
	ended := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.DeleteUserOtherSessions(t.Context(), memberid.From(f.member), kept.TokenHash)
		return err
	}, "ending the other sessions did not wait for the member's row")
	_, err = holder.Exec(t.Context(), "DELETE FROM sessions WHERE user_id = $1", f.member)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))

	// Then it finds its own session gone, with no deadlock.
	require.ErrorIs(t, postgrestest.Receive(t, ended, "ending the other sessions did not end"), session.ErrNotFound)
}

// A sign-in at the cap locks every session it ends before it deletes a
// connect state of one: a state goes with its session, after it in the lock
// order. With the expired sessions deleted first, on their own, their
// states would be held while the sign-in waits for the next session.
func TestStartSignInLockOrder(t *testing.T) {
	// Given a member at the cap, with an expired session that holds a
	// connect state, whose session used longest ago is held.
	f := newMemberAccounts(t)
	fillSessions(t, f, session.MaxSessions)
	expired := session.State{TokenHash: sha256.Sum256([]byte("expired")), CreatedAt: fixtureTime.Add(-time.Hour), LastUsedAt: fixtureTime.Add(-time.Hour), ExpiresAt: fixtureTime.Add(-time.Minute)}
	insertSession(t, f.db.pool, memberid.From(f.member), expired)
	_, err := f.conn.Exec(t.Context(), insertConnectState, f.member, expired.TokenHash[:])
	require.NoError(t, err)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM sessions WHERE token_hash = sha256('live1') FOR UPDATE")
	require.NoError(t, err)

	// When they sign in.
	signedIn := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := signInNew(t, f)
		return err
	}, "the sign-in did not wait for the held session")

	// Then the state is still free while the sign-in waits.
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM connect_states FOR UPDATE NOWAIT")
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, signedIn, "the sign-in did not end"))
	assert.Equal(t, session.MaxSessions, memberRowCount(t, f.conn, "sessions", f.member))
}

// A session that is used while a sign-in waits to end it still ends, so the
// member never holds more than [session.MaxSessions].
func TestStartSignInCapBesideLastUse(t *testing.T) {
	// Given a member at the cap, and a transaction that saves a new last use
	// of the session used longest ago.
	f := newMemberAccounts(t)
	fillSessions(t, f, session.MaxSessions)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "UPDATE sessions SET last_used_at = $1 WHERE token_hash = sha256('live1')", fixtureTime)
	require.NoError(t, err)

	// When they sign in, and the last use is committed meanwhile.
	var ended int
	signedIn := postgrestest.Blocked(t, f.db.pool, func() error {
		var err error
		ended, err = signInNew(t, f)
		return err
	}, "the sign-in did not wait for the session's last use")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, signedIn, "the sign-in did not end"))

	// Then that session has ended, and the member is at the cap.
	assert.Equal(t, 1, ended)
	_, err = f.db.ReadSessionIdentity(t.Context(), sha256.Sum256([]byte("live1")))
	require.ErrorIs(t, err, session.ErrNotFound)
	assert.Equal(t, session.MaxSessions, memberRowCount(t, f.conn, "sessions", f.member))
}

// An expired session that is used while a sign-in waits to delete it goes as
// an expired one: the sign-in does not count it as a live one it ended.
func TestStartSignInExpiredBesideLastUse(t *testing.T) {
	// Given a member whose one session reached the idle limit, and a
	// transaction that saves a new last use of it.
	f := newMemberAccounts(t)
	idle := sessionOf("idle")
	idle.CreatedAt, idle.LastUsedAt = fixtureExpiry.LastUsedBy, fixtureExpiry.LastUsedBy
	insertSession(t, f.db.pool, memberid.From(f.member), idle)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "UPDATE sessions SET last_used_at = $1 WHERE token_hash = $2", fixtureTime, idle.TokenHash[:])
	require.NoError(t, err)

	// When they sign in, and the last use is committed meanwhile.
	var ended int
	signedIn := postgrestest.Blocked(t, f.db.pool, func() error {
		var err error
		ended, err = signInNew(t, f)
		return err
	}, "the sign-in did not wait for the session's last use")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, signedIn, "the sign-in did not end"))

	// Then only the new session is left, and no live one was ended.
	assert.Zero(t, ended)
	assert.Equal(t, 1, memberRowCount(t, f.conn, "sessions", f.member))
}

// Of two sessions last used at the same time, the one lower in the member's
// list ends, which [DB.ReadUserSessions] orders: the one signed in to first,
// or, of two signed in to together, the one with the lower ID.
func TestStartSignInTieBreak(t *testing.T) {
	const lowID, highID = "00000000-0000-4000-8000-000000000000", "ffffffff-ffff-4fff-bfff-ffffffffffff"
	for _, c := range []struct {
		name string
		// earlier is how long before live2 the member signed in to live1.
		earlier          time.Duration
		live1ID, live2ID string
	}{
		// Its higher ID would keep it if the sign-in times did not decide.
		{"the one signed in to first ends", time.Minute, highID, lowID},
		// NOTE: Without the ID in the order, PostgreSQL keeps live1, which it
		// does not document. The test needs that only to fail without the ID.
		{"of two signed in to together, the one with the lower ID ends", 0, lowID, highID},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a member at the cap, whose two sessions used longest ago,
			// live1 and live2, were last used at the same time.
			f := newMemberAccounts(t)
			fillSessions(t, f, session.MaxSessions)
			usedAt, signedInAt := fixtureTime.Add(-time.Hour), fixtureTime.Add(-2*time.Hour)
			_, err := f.conn.Exec(t.Context(), `UPDATE sessions SET last_used_at = $1, created_at = tied.created_at, id = tied.id
				FROM (VALUES ('live1', $2::timestamptz, $3::uuid), ('live2', $4, $5)) tied (secret, created_at, id)
				WHERE token_hash = sha256(tied.secret::bytea)`, usedAt, signedInAt.Add(-c.earlier), c.live1ID, signedInAt, c.live2ID)
			require.NoError(t, err)

			// When they sign in.
			ended, err := signInNew(t, f)
			require.NoError(t, err)

			// Then only live1 has ended.
			assert.Equal(t, 1, ended)
			var left []string
			require.NoError(t, f.conn.QueryRow(t.Context(), `SELECT array_agg(name ORDER BY name) FROM unnest(ARRAY['live1', 'live2']) name
				WHERE EXISTS (SELECT FROM sessions WHERE token_hash = sha256(name::bytea))`).Scan(&left))
			assert.Equal(t, []string{"live2"}, left)
		})
	}
}

// A sign-in at the cap never ends its own session, not even when the clock
// of the copy of the API it reached runs behind the others'.
func TestStartSignInSlowClock(t *testing.T) {
	// Given a member at the cap, whose sessions were all used after the time
	// of the copy that answers their sign-in.
	f := newMemberAccounts(t)
	fillSessions(t, f, session.MaxSessions)
	_, err := f.conn.Exec(t.Context(), "UPDATE sessions SET last_used_at = last_used_at + interval '2 hours' WHERE user_id = $1", f.member)
	require.NoError(t, err)

	// When they sign in.
	ended, err := signInNew(t, f)
	require.NoError(t, err)

	// Then the new session is saved, in the place of one of the others.
	assert.Equal(t, 1, ended)
	assert.Equal(t, session.MaxSessions, memberRowCount(t, f.conn, "sessions", f.member))
	assert.Equal(t, sessionOf("new"), readSession(t, f.db, sessionOf("new").TokenHash))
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
