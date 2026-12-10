package identitystore

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/passwordreset"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/session"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fakeRecoveryJobs saves each recovery notice as a row of
// test_recovery_notices in the transaction it is given, as DBOS's enqueue
// does, so a test sees whether the notice committed. err fails the enqueue.
// It implements only recovery's job: a call to another feature's job
// reaches the nil [Jobs] and panics, failing the test.
type fakeRecoveryJobs struct {
	Jobs
	err error
}

func (w fakeRecoveryJobs) EnqueueRecoveryNotice(ctx context.Context, tx pgx.Tx, userID memberid.ID, recoveredAt time.Time) error {
	if w.err != nil {
		return w.err
	}
	_, err := tx.Exec(ctx, "INSERT INTO test_recovery_notices (user_id, recovered_at) VALUES ($1, $2)", userID.Int64(), recoveredAt)
	return err
}

// recoveryNotices lists the user IDs of the saved recovery notices.
func recoveryNotices(t *testing.T, conn *pgx.Conn) []int64 {
	t.Helper()
	rows, err := conn.Query(t.Context(), "SELECT user_id FROM test_recovery_notices ORDER BY user_id")
	require.NoError(t, err)
	ids, err := pgx.CollectRows(rows, pgx.RowTo[int64])
	require.NoError(t, err)
	return ids
}

// recoveredHash is the password hash the recoveries of these tests save.
const recoveredHash = setupTestHash

// recoveryChange accepts any account and returns the recovery that saves
// [recoveredHash] at the fixture's time.
func (f *confirmationFixture) recoveryChange(account.User) (recovery.Change, error) {
	return recovery.Change{PasswordHash: passwordhash.From(recoveredHash), At: f.now}, nil
}

// recoveryStorage returns storage on f's database that saves recovery
// notices through the real job client, as the program does. The client
// closes when the test ends.
func recoveryStorage(t *testing.T, f *confirmationFixture) *DB {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(f.conn.Config().ConnString()), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	return New(f.db.pool, identityjobs.NewClient(kit))
}

// savedNotices returns how many recovery notices DBOS holds.
func savedNotices(t *testing.T, conn *pgx.Conn) int {
	t.Helper()
	return rowCount(t, conn, "SELECT count(*) FROM dbos.workflow_status WHERE name = 'amplop.recovery-notice'")
}

// rowCount returns the count query reads with args.
func rowCount(t *testing.T, conn *pgx.Conn, query string, args ...any) int {
	t.Helper()
	var count int
	require.NoError(t, conn.QueryRow(t.Context(), query, args...).Scan(&count))
	return count
}

func newRecovery(t *testing.T) *confirmationFixture {
	t.Helper()
	f, _ := newReplacement(t)
	f.db = New(f.db.pool, fakeRecoveryJobs{})
	_, err := f.conn.Exec(t.Context(), `
 CREATE TABLE test_recovery_notices (user_id bigint NOT NULL, recovered_at timestamptz NOT NULL);
 INSERT INTO sign_in_challenges (user_id, token_hash, expires_at)
 SELECT id, decode(md5(email), 'hex'), now() + interval '5 minutes' FROM users;
 INSERT INTO sign_in_attempts (email, client_prefix, created_at) VALUES
 ('admin@example.com', '127.0.0.1', now()),
 ('admin@example.com', '127.0.0.2', now()),
 ('other@example.com', '127.0.0.1', now()),
 (NULL, '127.0.0.1', now());
 INSERT INTO totp_attempts (user_id, created_at) SELECT id, now() FROM users WHERE role='member';
 INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at)
 SELECT decode(md5(email), 'hex'), id, email, now(), now() + interval '1 hour' FROM users;`)
	require.NoError(t, err)
	return f
}

// Snapshot every affected table so rollback and account isolation checks cover
// values as well as row counts, including setup attempts with no email key.
func recoverySnapshot(t *testing.T, conn *pgx.Conn, userID int64) string {
	t.Helper()
	var snapshot string
	err := conn.QueryRow(t.Context(), `SELECT jsonb_build_array(
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM users t WHERE id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY user_id) FROM user_totp t WHERE user_id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM totp_backup_codes t WHERE user_id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM sessions t WHERE user_id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM sign_in_challenges t WHERE user_id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM totp_attempts t WHERE user_id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM password_reset_links t WHERE user_id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM sign_in_attempts t WHERE email=(SELECT email FROM users WHERE id=$1) OR email IS NULL),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM audit_events t WHERE target_user_id=$1)
 )::text`, userID).Scan(&snapshot)
	require.NoError(t, err)
	return snapshot
}

func TestRecoveryPersistence(t *testing.T) {
	f := newRecovery(t)
	foreign := recoverySnapshot(t, f.conn, f.foreign.UserID)

	err := recovery.NewCommand(f.db, f.clock).Recover(t.Context(), " \tADMIN@EXAMPLE.COM\t", sensitive.NewText("a new recovery password"))

	require.NoError(t, err)
	credentials, err := f.db.ReadCredentials(t.Context(), "admin@example.com")
	require.NoError(t, err)
	match, err := credentials.PasswordHash.Verify(t.Context(), sensitive.NewText("a new recovery password"))
	require.NoError(t, err)
	assert.True(t, match)
	assert.Equal(t, account.RoleAdmin, credentials.User.Role)
	for _, table := range []string{"user_totp", "totp_backup_codes", "sessions", "sign_in_challenges", "totp_attempts", "password_reset_links"} {
		var count int
		require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM "+table+" WHERE user_id=$1", f.state.UserID).Scan(&count))
		assert.Zero(t, count, table)
	}
	var attempts, events int
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_attempts WHERE email='admin@example.com'").Scan(&attempts))
	assert.Zero(t, attempts)
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM audit_events WHERE target_user_id=$1 AND actor_user_id IS NULL AND action='admin-recovered'", f.state.UserID).Scan(&events))
	assert.Equal(t, 1, events)
	assert.Equal(t, foreign, recoverySnapshot(t, f.conn, f.foreign.UserID))

	assert.Equal(t, []int64{f.state.UserID}, recoveryNotices(t, f.conn), "the notice commits with the recovery")

	err = recovery.NewCommand(f.db, f.clock).Recover(t.Context(), "admin@example.com", sensitive.NewText("another recovery password"))
	require.NoError(t, err, "recovery also works without a factor or sessions")
	assert.Len(t, recoveryNotices(t, f.conn), 2, "each recovery saves its own notice")
}

// A recovery is recorded at its clock's time, which its notice reports.
func TestRecoveryTime(t *testing.T) {
	f := newRecovery(t)

	err := recovery.NewCommand(f.db, f.clock).Recover(t.Context(), "admin@example.com", sensitive.NewText("a new recovery password"))
	require.NoError(t, err)

	var occurred, reported time.Time
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT occurred_at FROM audit_events WHERE action = 'admin-recovered'").Scan(&occurred))
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT recovered_at FROM test_recovery_notices").Scan(&reported))
	assert.Equal(t, f.now, occurred.UTC())
	assert.Equal(t, f.now, reported.UTC())
}

// A notice DBOS refuses to save fails the recovery with DBOS's error, and
// the recovery changes nothing.
func TestUpdateRecoveryNoticeNotSaved(t *testing.T) {
	f := newRecovery(t)
	db := recoveryStorage(t, f)
	before := recoverySnapshot(t, f.conn, f.state.UserID)
	// DBOS keeps one row per workflow in this table.
	_, err := f.conn.Exec(t.Context(), `
		CREATE FUNCTION reject_notice() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'notice rejected'; END $$;
		CREATE TRIGGER reject_notice BEFORE INSERT ON dbos.workflow_status FOR EACH ROW EXECUTE FUNCTION reject_notice();`)
	require.NoError(t, err)

	err = db.UpdateRecovery(t.Context(), memberid.From(f.state.UserID), f.recoveryChange)

	require.ErrorContains(t, err, "notice rejected")
	assert.Equal(t, before, recoverySnapshot(t, f.conn, f.state.UserID))
	assert.Zero(t, savedNotices(t, f.conn))
}

// A recovery refused at its audit event or at commit rolls back every
// change, and the notice with it.
func TestUpdateRecoveryRollsBack(t *testing.T) {
	for _, c := range []struct{ name, trigger string }{
		{"audit", "CREATE TRIGGER reject_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION reject_recovery()"},
		{"commit", "CREATE CONSTRAINT TRIGGER reject_write AFTER INSERT ON audit_events DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_recovery()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRecovery(t)
			db := recoveryStorage(t, f)
			before := recoverySnapshot(t, f.conn, f.state.UserID)
			_, err := f.conn.Exec(t.Context(), `CREATE FUNCTION reject_recovery() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'recovery rejected'; END $$`)
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), c.trigger)
			require.NoError(t, err)

			err = db.UpdateRecovery(t.Context(), memberid.From(f.state.UserID), f.recoveryChange)

			require.ErrorContains(t, err, "recovery rejected")
			assert.Equal(t, before, recoverySnapshot(t, f.conn, f.state.UserID))
			assert.Zero(t, savedNotices(t, f.conn), "the notice rolls back with the recovery")
		})
	}
}

func TestRecoveryMissingUser(t *testing.T) {
	db, _ := setupStorage(t)
	called := false
	err := db.UpdateRecovery(t.Context(), memberid.From(1), func(account.User) (recovery.Change, error) {
		called = true
		return recovery.Change{PasswordHash: passwordhash.From("unused"), At: microtime.Now()}, nil
	})

	require.ErrorIs(t, err, account.ErrUserNotFound)
	assert.False(t, called)
}

// A sign-in saving its session and a recovery never interleave, in
// either order: a recovery waits for the sign-in and then ends its
// session, and a sign-in that waited reads the recovered password hash.
func TestUpdateRecoveryWaitsForSignIn(t *testing.T) {
	t.Run("sign-in first", func(t *testing.T) {
		f := newRecovery(t)
		db := recoveryStorage(t, f)
		issued := f.state
		issued.TokenHash = sha256.Sum256([]byte("issued"))
		finish := postgrestest.HoldInCallback(t, f.db.pool, func(pause func() error) error {
			return db.StartSignIn(t.Context(), f.state.UserID, func(session.SignInState) (session.SignInChange, error) {
				if err := pause(); err != nil {
					return session.SignInChange{}, err
				}
				return session.SignInChange{Step: session.SignInStepComplete, Session: issued, Expiry: session.Expiry{ExpiresBy: f.now, LastUsedBy: f.now}, Cutoff: f.now}, nil
			})
		})

		recovered := postgrestest.Blocked(t, f.db.pool, func() error {
			return db.UpdateRecovery(t.Context(), memberid.From(f.state.UserID), f.recoveryChange)
		}, "the recovery did not wait for the sign-in")
		require.NoError(t, finish())
		require.NoError(t, postgrestest.Receive(t, recovered))

		var sessions int
		require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM sessions WHERE user_id=$1", f.state.UserID).Scan(&sessions))
		assert.Zero(t, sessions, "the recovery ended the session the sign-in saved")
	})

	t.Run("recovery first", func(t *testing.T) {
		f := newRecovery(t)
		db := recoveryStorage(t, f)
		finish := postgrestest.HoldInCallback(t, f.db.pool, func(pause func() error) error {
			return db.UpdateRecovery(t.Context(), memberid.From(f.state.UserID), func(account.User) (recovery.Change, error) {
				if err := pause(); err != nil {
					return recovery.Change{}, err
				}
				return f.recoveryChange(account.User{})
			})
		})
		stop := errors.New("sign-in stopped by the test")
		var seen string
		signedIn := postgrestest.Blocked(t, f.db.pool, func() error {
			return db.StartSignIn(t.Context(), f.state.UserID, func(state session.SignInState) (session.SignInChange, error) {
				seen = state.PasswordHash
				return session.SignInChange{}, stop
			})
		}, "the sign-in did not wait for the recovery")

		require.NoError(t, finish())
		require.ErrorIs(t, postgrestest.Receive(t, signedIn), stop)
		assert.Equal(t, recoveredHash, seen)
	})
}

// Recovery ends every way into the account: its sessions, unfinished
// sign-ins, failed sign-in attempts, factor and backup codes, code
// attempts and reset links. Another account's rows and setup's attempts,
// which have no email, stay.
func TestUpdateRecoveryClears(t *testing.T) {
	f := newRecovery(t)
	db := recoveryStorage(t, f)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO totp_attempts (user_id, created_at) VALUES ($1, now())", f.state.UserID)
	require.NoError(t, err)
	cleared := []string{
		"SELECT count(*) FROM sessions WHERE user_id=$1",
		"SELECT count(*) FROM sign_in_challenges WHERE user_id=$1",
		"SELECT count(*) FROM sign_in_attempts WHERE email=(SELECT email FROM users WHERE id=$1)",
		"SELECT count(*) FROM user_totp WHERE user_id=$1",
		"SELECT count(*) FROM totp_backup_codes WHERE user_id=$1",
		"SELECT count(*) FROM totp_attempts WHERE user_id=$1",
		"SELECT count(*) FROM password_reset_links WHERE user_id=$1",
	}
	for _, query := range cleared {
		require.Positive(t, rowCount(t, f.conn, query, f.state.UserID), "the fixture holds rows: %s", query)
	}
	foreign := recoverySnapshot(t, f.conn, f.foreign.UserID)
	const countSetupAttempts = "SELECT count(*) FROM sign_in_attempts WHERE email IS NULL"
	setupAttempts := rowCount(t, f.conn, countSetupAttempts)
	require.Positive(t, setupAttempts)

	err = db.UpdateRecovery(t.Context(), memberid.From(f.state.UserID), f.recoveryChange)

	require.NoError(t, err)
	for _, query := range cleared {
		assert.Zero(t, rowCount(t, f.conn, query, f.state.UserID), query)
	}
	assert.Equal(t, foreign, recoverySnapshot(t, f.conn, f.foreign.UserID))
	assert.Equal(t, setupAttempts, rowCount(t, f.conn, countSetupAttempts))
	assert.Equal(t, 1, savedNotices(t, f.conn), "the notice is saved with the recovery")
}

// A reset link sent before recovery cannot replace the password the
// operator chose.
func TestRecoveryEndsResetLinks(t *testing.T) {
	f := newRecovery(t)
	secret, _ := saveResetLink(t, f.conn, f.state.UserID, "admin@example.com")
	err := recovery.NewCommand(f.db, f.clock).Recover(t.Context(), "admin@example.com", sensitive.NewText("a new recovery password"))
	require.NoError(t, err)

	_, err = resetCompletion(t, f.db, func() time.Time { return resetNow }).Complete(t.Context(), secret, "admin@example.com", resetPassword)

	require.ErrorIs(t, err, passwordreset.ErrLinkInvalid)
	credentials, err := f.db.ReadCredentials(t.Context(), "admin@example.com")
	require.NoError(t, err)
	match, err := credentials.PasswordHash.Verify(t.Context(), sensitive.NewText("a new recovery password"))
	require.NoError(t, err)
	assert.True(t, match, "the recovered password stays")
}

// A notice reads its recipient's current email and whether they are
// active, and the recovered account's email, empty when it is gone; a
// missing recipient is [account.ErrUserNotFound].
func TestRecoveryNoticeRead(t *testing.T) {
	// Given a recovered administrator and another, later deactivated.
	db, conn := setupStorage(t)
	recovered := verificationUser(t, conn, "admin@example.com")
	other := verificationUser(t, conn, "other@example.com")

	own, err := db.ReadRecoveryNotice(t.Context(), memberid.From(recovered), memberid.From(recovered))
	require.NoError(t, err)
	alert, err := db.ReadRecoveryNotice(t.Context(), memberid.From(recovered), memberid.From(other))
	require.NoError(t, err)
	_, err = conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", other)
	require.NoError(t, err)
	deactivated, err := db.ReadRecoveryNotice(t.Context(), memberid.From(recovered), memberid.From(other))
	require.NoError(t, err)
	gone, err := db.ReadRecoveryNotice(t.Context(), memberid.From(other+1), memberid.From(recovered))
	require.NoError(t, err)
	_, missingErr := db.ReadRecoveryNotice(t.Context(), memberid.From(recovered), memberid.From(other+1))

	assert.Equal(t, recovery.NoticeState{RecipientEmail: "admin@example.com", RecipientActive: true, RecoveredEmail: "admin@example.com"}, own)
	assert.Equal(t, recovery.NoticeState{RecipientEmail: "other@example.com", RecipientActive: true, RecoveredEmail: "admin@example.com"}, alert)
	assert.False(t, deactivated.RecipientActive)
	assert.Empty(t, gone.RecoveredEmail, "a recovered account that is gone")
	require.ErrorIs(t, missingErr, account.ErrUserNotFound)
}

func TestRecoveryNoticeAdministrators(t *testing.T) {
	// Given two active administrators, a deactivated one, and a member.
	db, conn := setupStorage(t)
	var admins []int64
	for _, email := range []string{"first@example.com", "gone@example.com", "second@example.com"} {
		id := verificationUser(t, conn, email)
		_, err := conn.Exec(t.Context(), "UPDATE users SET role = 'admin' WHERE id = $1", id)
		require.NoError(t, err)
		admins = append(admins, id)
	}
	_, err := conn.Exec(t.Context(), "UPDATE users SET deactivated_at = now() WHERE id = $1", admins[1])
	require.NoError(t, err)
	verificationUser(t, conn, "member@example.com")

	ids, err := db.ListActiveAdministrators(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []memberid.ID{memberid.From(admins[0]), memberid.From(admins[2])}, ids)
}
