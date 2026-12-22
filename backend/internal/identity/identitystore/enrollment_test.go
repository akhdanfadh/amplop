package identitystore

import (
	"crypto/sha256"
	"log/slog"
	"strconv"
	"testing"
	"time"
	"uuid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// RFC 6238's SHA-1 secret matches code 287082 at Unix second 59.
const confirmationSecret = "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"

// confirmationFixture is an administrator whose enrollment's code was checked, so
// ten codes wait for token, with two sessions, another user's confirmed
// factor and session, and two earlier failed code attempts.
type confirmationFixture struct {
	db         *DB
	conn       *pgx.Conn
	sessions   *session.Service
	current    session.Authenticated
	user       memberid.ID // the administrator
	otherUser  memberid.ID
	state      session.State
	other      session.State
	foreign    session.State
	factor     *totp.Factor
	waiting    *totp.Waiting
	codes      totp.Codes
	attemptIDs []int64
	now        time.Time
}

func newConfirmation(t *testing.T) *confirmationFixture {
	t.Helper()
	db, conn := setupStorage(t)
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(setupTestHash), CreatedAt: fixtureTime}, nil
	})
	require.NoError(t, err)
	require.Positive(t, user.ID.Int64())
	var otherUser int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('other@example.com', 'unused', 'member', now()) RETURNING id").Scan(&otherUser))
	require.Positive(t, otherUser)
	ring := testKeyring(t)
	now := time.Unix(59, 0).UTC()
	clock := func() time.Time { return now }
	keyID, ciphertext, err := ring.Seal(sensitive.NewText(confirmationSecret), "totp:"+strconv.FormatInt(user.ID.Int64(), 10))
	require.NoError(t, err)
	require.NoError(t, saveFactor(t.Context(), db, user.ID.Int64(), totp.Factor{KeyID: keyID, Ciphertext: ciphertext, LastStep: -1, StartedAt: now.Add(-time.Minute)}))
	require.NoError(t, saveFactor(t.Context(), db, otherUser, totp.Factor{KeyID: "1", Ciphertext: []byte("other ciphertext"), ConfirmedAt: &now, LastStep: 1, StartedAt: now}))
	require.NoError(t, sqlc.New(conn).InsertTOTPBackupCode(t.Context(), sqlc.InsertTOTPBackupCodeParams{UserID: otherUser, CodeHash: setupTestHash}))

	// This cookie is the base64url encoding of 32 zero bytes.
	const cookie = "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	state := session.State{TokenHash: sha256.Sum256(make([]byte, 32)), CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(15 * time.Minute)}
	other, foreign := state, state
	other.TokenHash = sha256.Sum256([]byte("another session"))
	foreign.TokenHash = sha256.Sum256([]byte("another user's session"))
	insertSession(t, db.pool, user.ID, state)
	insertSession(t, db.pool, user.ID, other)
	insertSession(t, db.pool, memberid.From(otherUser), foreign)
	sessions := session.New(db, account.New(db), nil, nil, nil, clock, discard)
	current, err := sessions.Current(t.Context(), sensitive.NewText(cookie))
	require.NoError(t, err)
	throttle := totp.NewThrottle(db, clock, slog.New(slog.DiscardHandler))
	codes, err := totp.NewService(db, ring, acceptPasswords{}, totp.NewVerifier(clock), throttle, clock).VerifyCode(t.Context(), user.ID.Int64(), "287082")
	require.NoError(t, err)
	factor, err := db.ReadTOTP(t.Context(), user.ID.Int64())
	require.NoError(t, err)
	require.NotNil(t, factor)
	f := &confirmationFixture{
		db: db, conn: conn, sessions: sessions, current: current,
		user: user.ID, otherUser: memberid.From(otherUser), state: state, other: other, foreign: foreign,
		factor: factor, waiting: readWaitingCodes(t, conn, user.ID.Int64()), codes: codes, now: now,
	}
	require.NotNil(t, f.waiting)
	for range 2 {
		id, err := throttle.Begin(t.Context(), user.ID.Int64())
		require.NoError(t, err)
		f.attemptIDs = append(f.attemptIDs, id)
	}
	return f
}

// assertPendingConfirmation checks that nothing changed since the fixture.
func assertPendingConfirmation(t *testing.T, f *confirmationFixture) {
	t.Helper()
	factor, err := f.db.ReadTOTP(t.Context(), f.user.Int64())
	require.NoError(t, err)
	assert.Equal(t, f.factor, factor)
	assert.Equal(t, f.waiting, readWaitingCodes(t, f.conn, f.user.Int64()))
	rows, err := sqlc.New(f.conn).ReadTOTPBackupCodes(t.Context(), f.user.Int64())
	require.NoError(t, err)
	assert.Empty(t, rows)
	for _, row := range []session.State{f.state, f.other, f.foreign} {
		assert.Equal(t, row, readSession(t, f.db, row.TokenHash))
	}
}

// Two finishes of one enrollment, from two sessions of its member: the
// second waits for the first, which replaced every session of the member
// with its new one, so it changes nothing and one session is left.
func TestFinishTOTPParallel(t *testing.T) {
	// Given a member's enrollment, and a finish of it from one of their two
	// sessions, held once it was accepted.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at) VALUES ($1, '1', 'ciphertext', $2)", f.member, fixtureTime)
	require.NoError(t, err)
	first, second, replacement := sessionOf("first"), sessionOf("second"), sessionOf("replacement")
	insertSession(t, f.db.pool, memberid.From(f.member), first)
	insertSession(t, f.db.pool, memberid.From(f.member), second)
	change := func(state session.EnrollmentState, next session.State) session.EnrollmentChange {
		factor := *state.Factor
		factor.ConfirmedAt = &fixtureTime
		return session.EnrollmentChange{Factor: factor, Session: next}
	}
	finish := postgrestest.HoldInCallback(t, f.conn, func(pause func() error) error {
		return f.db.FinishTOTP(t.Context(), memberid.From(f.member), first.TokenHash, func(state session.EnrollmentState) (session.EnrollmentChange, error) {
			return change(state, replacement), pause()
		})
	})

	// When the other session finishes it too.
	accepted := false
	other := postgrestest.Blocked(t, f.db.pool, func() error {
		return f.db.FinishTOTP(t.Context(), memberid.From(f.member), second.TokenHash, func(state session.EnrollmentState) (session.EnrollmentChange, error) {
			accepted = true
			return change(state, sessionOf("second replacement")), nil
		})
	}, "the second finish did not wait for the first")
	require.NoError(t, finish())

	// Then it finds its session gone.
	require.ErrorIs(t, postgrestest.Receive(t, other, "the second finish did not end"), session.ErrNotFound)
	assert.False(t, accepted)
	var hashes [][]byte
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT array_agg(token_hash) FROM sessions WHERE user_id = $1", f.member).Scan(&hashes))
	assert.Equal(t, [][]byte{replacement.TokenHash[:]}, hashes)
}

// Ending a session by its ID beside that session's finish waits for the
// finish, whose new session replaced it, and then finds nothing to end: a
// session whose ending was answered is never given a new one.
func TestFinishTOTPHoldsSession(t *testing.T) {
	// Given a member's enrollment, and a finish of it held once it was
	// accepted.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at) VALUES ($1, '1', 'ciphertext', $2)", f.member, fixtureTime)
	require.NoError(t, err)
	current, replacement := sessionOf("current"), sessionOf("replacement")
	insertSession(t, f.db.pool, memberid.From(f.member), current)
	var id uuid.UUID
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT id FROM sessions WHERE token_hash = $1", current.TokenHash[:]).Scan(&id))
	finish := postgrestest.HoldInCallback(t, f.conn, func(pause func() error) error {
		return f.db.FinishTOTP(t.Context(), memberid.From(f.member), current.TokenHash, func(state session.EnrollmentState) (session.EnrollmentChange, error) {
			factor := *state.Factor
			factor.ConfirmedAt = &fixtureTime
			return session.EnrollmentChange{Factor: factor, Session: replacement}, pause()
		})
	})

	// When the finishing session is ended by its ID.
	ended := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.db.DeleteUserSession(t.Context(), memberid.From(f.member), id)
		return err
	}, "ending the session did not wait for its finish")
	require.NoError(t, finish())

	// Then it finds the session gone, and the replacement is left.
	require.ErrorIs(t, postgrestest.Receive(t, ended, "ending the session did not end"), session.ErrNotFound)
	var hashes [][]byte
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT array_agg(token_hash) FROM sessions WHERE user_id = $1", f.member).Scan(&hashes))
	assert.Equal(t, [][]byte{replacement.TokenHash[:]}, hashes)
}
