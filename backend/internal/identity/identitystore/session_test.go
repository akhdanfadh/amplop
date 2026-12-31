package identitystore

import (
	"context"
	"crypto/sha256"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/members"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/session"
	"amplop/internal/identity/util/passwordhash"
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
const insertConnectState = `INSERT INTO transient.connect_states (state_hash, user_id, session_id, code_verifier, created_at, expires_at)
	SELECT sha256('state'), $1, id, 'v', now(), now() FROM transient.sessions WHERE token_hash = $2`

// fillSessions gives member n live sessions, used one second apart, the
// first longest ago, all before fixtureTime.
func fillSessions(t *testing.T, f memberAccounts, n int) {
	t.Helper()
	_, err := f.conn.Exec(t.Context(), `INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at)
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
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM transient.sessions WHERE token_hash = $1 FOR UPDATE", other.TokenHash[:])
	require.NoError(t, err)

	// When the other sessions are ended, and the holder replaces them all.
	ended := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.DeleteUserOtherSessions(t.Context(), memberid.From(f.member), kept.TokenHash)
		return err
	}, "ending the other sessions did not wait for the member's row")
	_, err = holder.Exec(t.Context(), "DELETE FROM transient.sessions WHERE user_id = $1", f.member)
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
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM transient.sessions WHERE token_hash = sha256('live1') FOR UPDATE")
	require.NoError(t, err)

	// When they sign in.
	signedIn := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := signInNew(t, f)
		return err
	}, "the sign-in did not wait for the held session")

	// Then the state is still free while the sign-in waits.
	_, err = holder.Exec(t.Context(), "SELECT 1 FROM transient.connect_states FOR UPDATE NOWAIT")
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, signedIn, "the sign-in did not end"))
	assert.Equal(t, session.MaxSessions, memberRowCount(t, f.conn, "transient.sessions", f.member))
}

// The session a sign-in replaces goes in one statement with the member's own:
// deleted before or after them, it or they would hold a connect state, which
// comes later in the lock order, while the sign-in waits for the next session.
func TestStartSignInReplacedLockOrder(t *testing.T) {
	replaced := sessionOf("replaced")
	expired := session.State{TokenHash: sha256.Sum256([]byte("expired")), CreatedAt: fixtureTime.Add(-time.Hour), LastUsedAt: fixtureTime.Add(-time.Hour), ExpiresAt: fixtureTime.Add(-time.Minute)}
	for _, c := range []struct {
		name string
		// connects is the hash of the session that holds a connect state, and
		// held that of the one the sign-in waits for.
		connects, held [sha256.Size]byte
	}{
		{"the replaced one connects, the member's is held", replaced.TokenHash, expired.TokenHash},
		{"the member's connects, the replaced one is held", expired.TokenHash, replaced.TokenHash},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given an administrator's session to replace, and an expired one of
			// the member's, both to be deleted.
			f := newMemberAccounts(t)
			insertSession(t, f.db.pool, memberid.From(f.admin), replaced)
			insertSession(t, f.db.pool, memberid.From(f.member), expired)
			_, err := f.conn.Exec(t.Context(), insertConnectState, f.admin, c.connects[:])
			require.NoError(t, err)
			holder, err := f.conn.Begin(t.Context())
			require.NoError(t, err)
			defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
			_, err = holder.Exec(t.Context(), "SELECT 1 FROM transient.sessions WHERE token_hash = $1 FOR UPDATE", c.held[:])
			require.NoError(t, err)

			// When the member signs in over the administrator's.
			signedIn := postgrestest.Blocked(t, f.db.pool, func() error {
				_, err := f.db.StartSignIn(t.Context(), memberid.From(f.member), func(session.SignInState) (session.SignInChange, error) {
					return session.SignInChange{Step: session.SignInStepComplete, Session: sessionOf("new"), Expiry: fixtureExpiry, Cutoff: fixtureTime, Replaced: replaced.TokenHash}, nil
				})
				return err
			}, "the sign-in did not wait for the held session")

			// Then the state is still free while the sign-in waits.
			_, err = holder.Exec(t.Context(), "SELECT 1 FROM transient.connect_states FOR UPDATE NOWAIT")
			require.NoError(t, err)
			require.NoError(t, holder.Commit(t.Context()))
			require.NoError(t, postgrestest.Receive(t, signedIn, "the sign-in did not end"))
			assert.Zero(t, memberRowCount(t, f.conn, "transient.sessions", f.admin))
			assert.Equal(t, 1, memberRowCount(t, f.conn, "transient.sessions", f.member))
		})
	}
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
	_, err = holder.Exec(t.Context(), "UPDATE transient.sessions SET last_used_at = $1 WHERE token_hash = sha256('live1')", fixtureTime)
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
	assert.Equal(t, session.MaxSessions, memberRowCount(t, f.conn, "transient.sessions", f.member))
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
	_, err = holder.Exec(t.Context(), "UPDATE transient.sessions SET last_used_at = $1 WHERE token_hash = $2", fixtureTime, idle.TokenHash[:])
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
	assert.Equal(t, 1, memberRowCount(t, f.conn, "transient.sessions", f.member))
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
			_, err := f.conn.Exec(t.Context(), `UPDATE transient.sessions SET last_used_at = $1, created_at = tied.created_at, id = tied.id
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
				WHERE EXISTS (SELECT FROM transient.sessions WHERE token_hash = sha256(name::bytea))`).Scan(&left))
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
	_, err := f.conn.Exec(t.Context(), "UPDATE transient.sessions SET last_used_at = last_used_at + interval '2 hours' WHERE user_id = $1", f.member)
	require.NoError(t, err)

	// When they sign in.
	ended, err := signInNew(t, f)
	require.NoError(t, err)

	// Then the new session is saved, in the place of one of the others.
	assert.Equal(t, 1, ended)
	assert.Equal(t, session.MaxSessions, memberRowCount(t, f.conn, "transient.sessions", f.member))
	assert.Equal(t, sessionOf("new"), readSession(t, f.db, sessionOf("new").TokenHash))
}

// A password reset, a recovery, and a deactivation delete a member's sessions
// after every other row of theirs. A session takes its connect states along,
// which come after a member's own rows in the lock order
// (internal/infra/postgres), so a transaction that still waits for one of
// those rows must hold no connect state yet.
func TestSessionsDeletedLast(t *testing.T) {
	const (
		lockChallenge        = "SELECT 1 FROM transient.sign_in_challenges WHERE user_id = $1 FOR UPDATE"
		lockFactor           = "SELECT 1 FROM user_totp WHERE user_id = $1 FOR UPDATE"
		lockWaitingCodes     = "SELECT 1 FROM transient.totp_waiting_backup_codes WHERE user_id = $1 FOR UPDATE"
		lockResetLinks       = "SELECT 1 FROM transient.password_reset_links WHERE user_id = $1 FOR UPDATE"
		lockOtherResetLinks  = "SELECT 1 FROM transient.password_reset_links WHERE user_id <> $1 FOR UPDATE"
		lockVerificationLink = "SELECT 1 FROM transient.email_verification_links WHERE user_id = $1 FOR UPDATE"
	)
	link := sha256.Sum256([]byte("the member's reset link"))
	connecting := sessionOf("another user's").TokenHash // [newRecovery] saved this session of the member
	for _, c := range []struct {
		name string
		// end runs the transaction on the member.
		end func(ctx context.Context, db *DB, admin, member memberid.ID) error
		// rows are the statements that lock the rows it deletes, by name.
		rows map[string]string
	}{
		{"password reset", func(ctx context.Context, db *DB, _, _ memberid.ID) error {
			_, err := db.CompletePasswordReset(ctx, link, func(passwordreset.CompleteState) (passwordreset.CompleteChange, error) {
				return passwordreset.CompleteChange{PasswordHash: passwordhash.From(setupTestHash), ChangedAt: fixtureTime}, nil
			})
			return err
		}, map[string]string{
			"failed sign-ins": lockAccountSignIns, "unfinished sign-in": lockChallenge,
			"waiting backup codes": lockWaitingCodes, "reset links": lockResetLinks,
		}},
		{"recovery", func(ctx context.Context, db *DB, _, member memberid.ID) error {
			_, err := db.UpdateRecovery(ctx, member, recovery.Options{}, func(account.User) (recovery.Change, error) {
				return recovery.Change{PasswordHash: passwordhash.From(setupTestHash), At: fixtureTime}, nil
			})
			return err
		}, map[string]string{
			"factor": lockFactor, "wrong codes": lockAccountCodes,
			"failed sign-ins": lockAccountSignIns, "unfinished sign-in": lockChallenge, "reset links": lockResetLinks,
		}},
		{"recovery that removes system email", func(ctx context.Context, db *DB, _, member memberid.ID) error {
			_, err := db.UpdateRecovery(ctx, member, recovery.Options{RemoveSystemEmail: true}, func(account.User) (recovery.Change, error) {
				return recovery.Change{PasswordHash: passwordhash.From(setupTestHash), At: fixtureTime}, nil
			})
			return err
		}, map[string]string{"another account's reset link": lockOtherResetLinks}},
		{"deactivation", func(ctx context.Context, db *DB, admin, member memberid.ID) error {
			_, err := db.UpdateMember(ctx, admin, member, func(members.State) (members.Change, error) {
				return members.Change{Action: members.ActionDeactivate, At: fixtureTime}, nil
			})
			return err
		}, map[string]string{
			"unfinished sign-in": lockChallenge, "verification link": lockVerificationLink, "reset links": lockResetLinks,
		}},
	} {
		for row, lock := range c.rows {
			t.Run(c.name+" waits for "+row, func(t *testing.T) {
				// Given a member with a row of each kind and a session that holds a
				// connect state, and a transaction that holds one of those rows.
				f := newRecovery(t)
				db, member := recoveryStorage(t, f), f.otherUser.Int64()
				for _, statement := range []struct {
					sql  string
					args []any
				}{
					{"INSERT INTO transient.password_reset_links (token_hash, user_id, email, created_at, expires_at) VALUES ($1, $2, 'other@example.com', $3, $3)", []any{link[:], member, fixtureTime}},
					{"INSERT INTO transient.email_verification_links (token_hash, user_id, email, created_at, expires_at) VALUES ('\\x01', $1, 'other@example.com', $2, $2)", []any{member, fixtureTime}},
					{"INSERT INTO transient.totp_waiting_backup_codes (user_id, code_hashes, token_hash, expires_at) VALUES ($1, '{waiting code hash}', sha256('token'), $2)", []any{member, fixtureTime}},
					{insertConnectState, []any{member, connecting[:]}},
				} {
					_, err := f.conn.Exec(t.Context(), statement.sql, statement.args...)
					require.NoError(t, err, statement.sql)
				}
				holder, err := f.conn.Begin(t.Context())
				require.NoError(t, err)
				defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
				held, err := holder.Exec(t.Context(), lock, member)
				require.NoError(t, err)
				require.Positive(t, held.RowsAffected(), "there is no such row to wait for")

				// When the member's sign-ins are ended.
				ended := postgrestest.Blocked(t, f.db.pool, func() error { return c.end(t.Context(), db, f.user, f.otherUser) },
					"the transaction did not wait for the held row")

				// Then the connect state is still free while it waits.
				states, err := holder.Exec(t.Context(), "SELECT 1 FROM transient.connect_states FOR UPDATE NOWAIT")
				require.NoError(t, err)
				require.Equal(t, int64(1), states.RowsAffected())
				require.NoError(t, holder.Commit(t.Context()))
				require.NoError(t, postgrestest.Receive(t, ended, "the transaction did not end"))
				assert.Zero(t, memberRowCount(t, f.conn, "transient.sessions", member))
			})
		}
	}
}
