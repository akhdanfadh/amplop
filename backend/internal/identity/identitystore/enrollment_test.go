package identitystore

import (
	"crypto/sha256"
	"errors"
	"log/slog"
	"net/netip"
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
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/access"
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
	service    *session.Enrollment
	sessions   *session.Service
	current    session.Authenticated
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
	state := session.State{TokenHash: sha256.Sum256(make([]byte, 32)), UserID: user.ID, CreatedAt: now, LastUsedAt: now, ExpiresAt: now.Add(15 * time.Minute)}
	other, foreign := state, state
	other.TokenHash = sha256.Sum256([]byte("another session"))
	foreign.TokenHash, foreign.UserID = sha256.Sum256([]byte("another user's session")), memberid.From(otherUser)
	for _, row := range []session.State{state, other, foreign} {
		require.NoError(t, db.InsertSession(t.Context(), row))
	}
	sessions := session.NewService(db, account.New(db), nil, clock)
	current, err := sessions.Current(t.Context(), sensitive.NewText(cookie))
	require.NoError(t, err)
	throttle := totp.NewThrottle(db, clock, slog.New(slog.DiscardHandler))
	codes, err := totp.NewService(db, ring, acceptPasswords{}, totp.NewVerifier(clock), throttle, clock).VerifyCode(t.Context(), user.ID.Int64(), "287082")
	require.NoError(t, err)
	factor, err := db.ReadTOTP(t.Context(), user.ID.Int64())
	require.NoError(t, err)
	require.NotNil(t, factor)
	f := &confirmationFixture{
		db: db, conn: conn, sessions: sessions, current: current, state: state, other: other, foreign: foreign,
		factor: factor, waiting: readWaitingCodes(t, conn, user.ID.Int64()), codes: codes, now: now,
	}
	require.NotNil(t, f.waiting)
	f.service = session.NewEnrollment(db, clock)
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
	factor, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	assert.Equal(t, f.factor, factor)
	assert.Equal(t, f.waiting, readWaitingCodes(t, f.conn, f.state.UserID.Int64()))
	rows, err := sqlc.New(f.conn).ReadTOTPBackupCodes(t.Context(), f.state.UserID.Int64())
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
	first, second, replacement := sessionOf(f.member, "first"), sessionOf(f.member, "second"), sessionOf(f.member, "replacement")
	insertSession(t, f.db.pool, first)
	insertSession(t, f.db.pool, second)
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
			return change(state, sessionOf(f.member, "second replacement")), nil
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
	current, replacement := sessionOf(f.member, "current"), sessionOf(f.member, "replacement")
	insertSession(t, f.db.pool, current)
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
		return f.db.UpdateUserSession(t.Context(), memberid.From(f.member), id, func(session.State) (session.Change, error) {
			return session.Change{Action: session.Delete}, nil
		})
	}, "ending the session did not wait for its finish")
	require.NoError(t, finish())

	// Then it finds the session gone, and the replacement is left.
	require.ErrorIs(t, postgrestest.Receive(t, ended, "ending the session did not end"), session.ErrNotFound)
	var hashes [][]byte
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT array_agg(token_hash) FROM sessions WHERE user_id = $1", f.member).Scan(&hashes))
	assert.Equal(t, [][]byte{replacement.TokenHash[:]}, hashes)
}

func TestTOTPFinishStorage(t *testing.T) {
	f := newConfirmation(t)
	device := session.Device{UserAgent: "finishing browser", Addr: netip.MustParseAddr("2001:db8::5")}

	issued, err := f.service.Finish(t.Context(), f.current, f.codes.Token, device)
	require.NoError(t, err)
	assert.Equal(t, device, issued.State.Device)
	assert.Equal(t, 10, issued.BackupCodesLeft, "the count of the codes it activated")

	factor, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	require.NotNil(t, factor)
	require.NotNil(t, factor.ConfirmedAt)
	assert.True(t, f.now.Equal(*factor.ConfirmedAt), "confirmed at %v", *factor.ConfirmedAt)
	assert.Equal(t, f.factor.LastStep, factor.LastStep)
	assert.Equal(t, f.factor.Ciphertext, factor.Ciphertext)
	rows, err := sqlc.New(f.conn).ReadTOTPBackupCodes(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	require.Len(t, rows, 10)
	for i, row := range rows {
		require.NoError(t, totp.VerifyBackupCode(t.Context(), f.codes.Codes[i], row.CodeHash), "the saved codes become active")
	}
	assert.Nil(t, readWaitingCodes(t, f.conn, f.state.UserID.Int64()), "the display copy is deleted")
	assert.Equal(t, issued.State, readSession(t, f.db, issued.State.TokenHash))
	current, err := f.sessions.Current(t.Context(), issued.Secret)
	require.NoError(t, err)
	assert.Equal(t, f.state.UserID, current.Identity.User.ID)
	assert.Equal(t, access.Admin, current.Identity.Access)
	for _, hash := range [][sha256.Size]byte{f.state.TokenHash, f.other.TokenHash} {
		err := f.db.UpdateSession(t.Context(), hash, func(session.State) (session.Change, error) {
			t.Error("old session survived finishing")
			return session.Change{}, nil
		})
		require.ErrorIs(t, err, session.ErrNotFound)
	}
	assert.Equal(t, f.foreign, readSession(t, f.db, f.foreign.TokenHash))
	foreignHashes, err := sqlc.New(f.conn).ReadTOTPBackupCodes(t.Context(), f.foreign.UserID.Int64())
	require.NoError(t, err)
	require.Len(t, foreignHashes, 1)
	assert.Equal(t, setupTestHash, foreignHashes[0].CodeHash)
	var count int
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts WHERE user_id = $1", f.state.UserID.Int64()).Scan(&count))
	assert.Equal(t, len(f.attemptIDs), count, "finishing checks no code and leaves attempts alone")
}

func TestTOTPFinishRollback(t *testing.T) {
	for _, c := range []struct {
		name, trigger string
	}{
		{"backup insert", "CREATE TRIGGER reject_write BEFORE INSERT ON totp_backup_codes FOR EACH ROW EXECUTE FUNCTION reject_confirmation()"},
		{"waiting removal", "CREATE TRIGGER reject_write BEFORE DELETE ON totp_waiting_backup_codes FOR EACH ROW EXECUTE FUNCTION reject_confirmation()"},
		{"session insert", "CREATE TRIGGER reject_write BEFORE INSERT ON sessions FOR EACH ROW EXECUTE FUNCTION reject_confirmation()"},
		{"commit", "CREATE CONSTRAINT TRIGGER reject_write AFTER INSERT ON totp_backup_codes DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_confirmation()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newConfirmation(t)
			_, err := f.conn.Exec(t.Context(), `CREATE FUNCTION reject_confirmation() RETURNS trigger LANGUAGE plpgsql AS
				$$ BEGIN RAISE EXCEPTION 'forced confirmation failure'; END $$`)
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), c.trigger)
			require.NoError(t, err)

			issued, err := f.service.Finish(t.Context(), f.current, f.codes.Token, session.Device{})

			require.ErrorContains(t, err, "forced confirmation failure")
			assert.Empty(t, issued, "no new secret may escape a failed write or commit")
			assertPendingConfirmation(t, f)
		})
	}
}

func TestTOTPFinishRejected(t *testing.T) {
	f := newConfirmation(t)
	rejected := errors.New("finishing rejected")
	err := f.db.FinishTOTP(t.Context(), f.state.UserID, f.state.TokenHash, func(state session.EnrollmentState) (session.EnrollmentChange, error) {
		// Storage assigns the ID; the rest is the inserted state.
		got := state.Session
		assert.NotEqual(t, uuid.Nil(), got.ID)
		got.ID = uuid.Nil()
		assert.Equal(t, f.state, got)
		assert.Equal(t, f.factor, state.Factor)
		assert.Equal(t, f.waiting, state.Waiting)
		return session.EnrollmentChange{}, rejected
	})
	require.ErrorIs(t, err, rejected)
	assertPendingConfirmation(t, f)

	for _, c := range []struct {
		userID int64
		hash   [sha256.Size]byte
	}{
		{memberid.From(f.state.UserID.Int64() + 1000).Int64(), f.state.TokenHash},
		{f.foreign.UserID.Int64(), f.state.TokenHash},
		{f.state.UserID.Int64(), [sha256.Size]byte{}},
	} {
		err := f.db.FinishTOTP(t.Context(), memberid.From(c.userID), c.hash, func(session.EnrollmentState) (session.EnrollmentChange, error) {
			t.Error("missing or wrongly owned session reached callback")
			return session.EnrollmentChange{}, nil
		})
		require.ErrorIs(t, err, session.ErrNotFound)
	}
}

func TestTOTPFinishParallel(t *testing.T) {
	f := newConfirmation(t)
	start := make(chan struct{})
	type result struct {
		value session.Finished
		err   error
	}
	results := make(chan result, 2)
	for range 2 {
		go func() {
			<-start
			value, err := f.service.Finish(t.Context(), f.current, f.codes.Token, session.Device{})
			results <- result{value, err}
		}()
	}
	close(start)

	var accepted, denied int
	for range 2 {
		r := postgrestest.Receive(t, results, "a finish did not finish")
		if errors.Is(r.err, session.ErrUnauthenticated) {
			assert.Empty(t, r.value)
			denied++
			continue
		}
		require.NoError(t, r.err)
		accepted++
	}
	assert.Equal(t, 1, accepted)
	assert.Equal(t, 1, denied, "the loser finds its session replaced")
	var sessions, hashes, waiting int
	err := f.conn.QueryRow(t.Context(), `SELECT
		(SELECT count(*) FROM sessions WHERE user_id = $1),
		(SELECT count(*) FROM totp_backup_codes WHERE user_id = $1),
		(SELECT count(*) FROM totp_waiting_backup_codes WHERE user_id = $1)`, f.state.UserID.Int64()).Scan(&sessions, &hashes, &waiting)
	require.NoError(t, err)
	assert.Equal(t, 1, sessions)
	assert.Equal(t, 10, hashes)
	assert.Zero(t, waiting)
}

func TestSessionUserIndexDown(t *testing.T) {
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())
	err = postgres.DownTo(t.Context(), databaseSettings(url), 7)
	require.NoError(t, err)
	var present bool
	const exists = "SELECT to_regclass('public.sessions_user_idx') IS NOT NULL"
	require.NoError(t, conn.QueryRow(t.Context(), exists).Scan(&present))
	assert.False(t, present)
	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)
	require.NoError(t, conn.QueryRow(t.Context(), exists).Scan(&present))
	assert.True(t, present)
}
