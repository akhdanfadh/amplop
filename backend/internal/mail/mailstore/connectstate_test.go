package mailstore

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/microtime"
)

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

// newConnectState returns a state for userID's session, reconnecting
// accountID unless it is 0.
func newConnectState(userID int64, session uuid.UUID, accountID int64) connectedaccount.ConnectState {
	now := microtime.Now().UTC()
	return connectedaccount.ConnectState{
		StateHash:    sha256.Sum256([]byte(uuid.New().String())),
		UserID:       userID,
		SessionID:    session,
		AccountID:    accountID,
		CodeVerifier: "verifier-1",
		CreatedAt:    now,
		ExpiresAt:    now.Add(time.Hour),
	}
}

// saveConnectState saves state as a start of its user that the throttle
// lets through.
func saveConnectState(t *testing.T, db *DB, state connectedaccount.ConnectState) error {
	t.Helper()
	return db.InsertConnectState(t.Context(), state.UserID, func([]time.Time) (connectedaccount.ConnectState, error) {
		return state, nil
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
	account, err := c.service.Connect(t.Context(), c.member, alexIdentity, "refresh-1")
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
	account, err := c.service.Connect(t.Context(), c.member, alexIdentity, "refresh-1")
	require.NoError(t, err)
	require.NoError(t, saveConnectState(t, c.db, newConnectState(c.member, session, 0)))
	require.NoError(t, saveConnectState(t, c.db, newConnectState(c.member, insertConnectingSession(t, c.conn, c.member), account.ID)))

	// When the first session signs out and the account is disconnected.
	_, err = c.conn.Exec(t.Context(), "DELETE FROM sessions WHERE id = $1", session)
	require.NoError(t, err)
	_, err = c.service.Disconnect(t.Context(), c.member, account.ID)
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
	err := db.InsertConnectState(t.Context(), member, func(started []time.Time) (connectedaccount.ConnectState, error) {
		seen = started
		return newConnectState(member, session, 0), nil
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
		return db.InsertConnectState(t.Context(), member, func([]time.Time) (connectedaccount.ConnectState, error) {
			return newConnectState(member, session, 0), pause()
		})
	})

	refused := errors.New("no room")
	second := postgrestest.Blocked(t, conn, func() error {
		return db.InsertConnectState(t.Context(), member, func(started []time.Time) (connectedaccount.ConnectState, error) {
			if len(started) > 0 {
				return connectedaccount.ConnectState{}, refused
			}
			return newConnectState(member, session, 0), nil
		})
	}, "the second start waits for the first")
	require.NoError(t, finish())

	require.ErrorIs(t, postgrestest.Receive(t, second), refused)
	assert.Equal(t, int64(1), countConnectStates(t, conn))
}

// A deactivated or missing member starts nothing.
func TestConnectStateDeactivated(t *testing.T) {
	db, conn := setupStorage(t)
	member := insertConnectingMember(t, conn, "member@example.com")
	session := insertConnectingSession(t, conn, member)
	_, err := conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", member)
	require.NoError(t, err)

	for _, userID := range []int64{member, missingUserID} {
		err := db.InsertConnectState(t.Context(), userID, func([]time.Time) (connectedaccount.ConnectState, error) {
			return newConnectState(member, session, 0), nil
		})

		require.ErrorIs(t, err, connectedaccount.ErrDeactivated)
	}
	assert.Equal(t, int64(0), countConnectStates(t, conn))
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
