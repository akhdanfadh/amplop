package identitystore

import (
	"context"
	"crypto/sha256"
	"errors"
	"testing"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identityjobs"
	"amplop/internal/identity/recovery"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/dbosutil"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recoveredHash is the password hash the recoveries of these tests save.
const recoveredHash = setupTestHash

// recoveryAccounts are an administrator who is recovered, with the session
// they use, and another member, whose rows must stay.
type recoveryAccounts struct {
	db        *DB
	conn      *pgx.Conn
	user      memberid.ID // the administrator
	otherUser memberid.ID
	state     session.State
	now       time.Time
}

// recoveryChange accepts any account and returns the recovery that saves
// [recoveredHash] at the fixture's time.
func (f *recoveryAccounts) recoveryChange(account.User) (recovery.Change, error) {
	return recovery.Change{PasswordHash: passwordhash.From(recoveredHash), At: f.now}, nil
}

// recoveryStorage returns storage on f's database that saves recovery
// notices through the real job client, as the program does. The client
// closes when the test ends.
func recoveryStorage(t *testing.T, f *recoveryAccounts) *DB {
	t.Helper()
	return withJobs(t, f.db, f.conn)
}

// withJobs returns db saving its jobs with the real job client, on conn's
// database.
func withJobs(t *testing.T, db *DB, conn *pgx.Conn) *DB {
	t.Helper()
	kit, err := dbosutil.NewClient(t.Context(), databaseSettings(conn.Config().ConnString()), "amplop test", discard)
	require.NoError(t, err)
	t.Cleanup(func() { assert.NoError(t, kit.Close()) })
	return New(db.pool, identityjobs.NewClient(kit))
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

// newRecovery saves an administrator to recover and a bystander, each with
// a confirmed factor, two backup codes, sessions, and a row of every other
// kind a recovery deletes.
func newRecovery(t *testing.T) *recoveryAccounts {
	t.Helper()
	db, conn := setupStorage(t)
	f := &recoveryAccounts{db: db, conn: conn, state: sessionOf("current"), now: fixtureTime}
	insert := func(email, role string) memberid.ID {
		var id int64
		require.NoError(t, conn.QueryRow(t.Context(),
			"INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'old hash', $2, $3) RETURNING id", email, role, fixtureTime).Scan(&id))
		return memberid.From(id)
	}
	f.user, f.otherUser = insert("admin@example.com", "admin"), insert("other@example.com", "member")
	insertSession(t, db.pool, f.user, f.state)
	insertSession(t, db.pool, f.user, sessionOf("another"))
	insertSession(t, db.pool, f.otherUser, sessionOf("another user's"))
	for _, id := range []memberid.ID{f.user, f.otherUser} {
		require.NoError(t, db.UpdateTOTP(t.Context(), id, func(totp.Record) (totp.Change, error) {
			return totp.Change{
				Factor:       &totp.Factor{Secret: encryption.SealedFrom("1", []byte("ciphertext")), ConfirmedAt: &fixtureTime, StartedAt: fixtureTime},
				BackupHashes: []passwordhash.Hash{passwordhash.From("first backup code"), passwordhash.From("second backup code")},
			}, nil
		}))
	}
	_, err := f.conn.Exec(t.Context(), `
 INSERT INTO transient.sign_in_challenges (user_id, token_hash, expires_at)
 SELECT id, decode(md5(email), 'hex'), now() + interval '5 minutes' FROM users;
 INSERT INTO transient.password_reset_links (token_hash, user_id, email, created_at, expires_at)
 SELECT decode(md5(email), 'hex'), id, email, now(), now() + interval '1 hour' FROM users;`)
	require.NoError(t, err)
	for _, attempt := range []struct {
		email  *string
		client string
	}{
		{new("admin@example.com"), "127.0.0.1"}, {new("admin@example.com"), "127.0.0.2"}, {new("other@example.com"), "127.0.0.1"}, {nil, "127.0.0.1"},
	} {
		saveSignInAttempt(t, f.conn, attempt.email, attempt.client, fixtureTime)
	}
	saveCodeAttempt(t, f.conn, f.otherUser.Int64(), fixtureTime)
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
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM transient.sessions t WHERE user_id=$1),
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM transient.sign_in_challenges t WHERE user_id=$1),
 `+accountCodesJSON+`,
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY token_hash) FROM transient.password_reset_links t WHERE user_id=$1),
 `+accountAndSetupSignInJSON+`,
 (SELECT jsonb_agg(to_jsonb(t) ORDER BY id) FROM audit_events t WHERE target_user_id=$1)
 )::text`, userID).Scan(&snapshot)
	require.NoError(t, err)
	return snapshot
}

// A notice DBOS refuses to save fails the recovery with DBOS's error, and
// the recovery changes nothing.
func TestUpdateRecoveryNoticeNotSaved(t *testing.T) {
	f := newRecovery(t)
	db := recoveryStorage(t, f)
	before := recoverySnapshot(t, f.conn, f.user.Int64())
	// DBOS keeps one row per workflow in this table.
	_, err := f.conn.Exec(t.Context(), `
		CREATE FUNCTION reject_notice() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'notice rejected'; END $$;
		CREATE TRIGGER reject_notice BEFORE INSERT ON dbos.workflow_status FOR EACH ROW EXECUTE FUNCTION reject_notice();`)
	require.NoError(t, err)

	_, err = db.UpdateRecovery(t.Context(), f.user, recovery.Options{}, f.recoveryChange)

	require.ErrorContains(t, err, "notice rejected")
	assert.Equal(t, before, recoverySnapshot(t, f.conn, f.user.Int64()))
	assert.Zero(t, savedNotices(t, f.conn))
}

// A recovery refused at one of its writes or at commit returns an error that
// names the write, and rolls back every change, and the notice with it.
func TestUpdateRecoveryRollsBack(t *testing.T) {
	for _, c := range []struct{ name, trigger, want string }{
		// The password's own write leaves this column alone, so it passes.
		{"stopped offer", "CREATE TRIGGER reject_write BEFORE UPDATE OF totp_offer_stopped_at ON users FOR EACH ROW EXECUTE FUNCTION reject_recovery()", "remove recovery factor: clear stopped TOTP offer: "},
		{"factor", "CREATE TRIGGER reject_write BEFORE DELETE ON user_totp FOR EACH ROW EXECUTE FUNCTION reject_recovery()", "remove recovery factor: delete TOTP factor: "},
		{"audit", "CREATE TRIGGER reject_write BEFORE INSERT ON audit_events FOR EACH ROW EXECUTE FUNCTION reject_recovery()", "record administrator recovery: "},
		{"commit", "CREATE CONSTRAINT TRIGGER reject_write AFTER INSERT ON audit_events DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_recovery()", ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newRecovery(t)
			db := recoveryStorage(t, f)
			before := recoverySnapshot(t, f.conn, f.user.Int64())
			_, err := f.conn.Exec(t.Context(), `CREATE FUNCTION reject_recovery() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'recovery rejected'; END $$`)
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), c.trigger)
			require.NoError(t, err)

			_, err = db.UpdateRecovery(t.Context(), f.user, recovery.Options{}, f.recoveryChange)

			require.ErrorContains(t, err, c.want+"ERROR: recovery rejected")
			assert.Equal(t, before, recoverySnapshot(t, f.conn, f.user.Int64()))
			assert.Zero(t, savedNotices(t, f.conn), "the notice rolls back with the recovery")
		})
	}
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
			_, err := db.StartSignIn(t.Context(), f.user, func(session.SignInState) (session.SignInChange, error) {
				if err := pause(); err != nil {
					return session.SignInChange{}, err
				}
				return session.SignInChange{Step: session.SignInStepComplete, Session: issued, Expiry: session.Expiry{ExpiresBy: f.now, LastUsedBy: f.now}, Cutoff: f.now}, nil
			})
			return err
		})

		recovered := postgrestest.Blocked(t, f.db.pool, func() error {
			_, err := db.UpdateRecovery(t.Context(), f.user, recovery.Options{}, f.recoveryChange)
			return err
		}, "the recovery did not wait for the sign-in")
		require.NoError(t, finish())
		require.NoError(t, postgrestest.Receive(t, recovered))

		var sessions int
		require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM transient.sessions WHERE user_id=$1", f.user.Int64()).Scan(&sessions))
		assert.Zero(t, sessions, "the recovery ended the session the sign-in saved")
	})

	t.Run("recovery first", func(t *testing.T) {
		f := newRecovery(t)
		db := recoveryStorage(t, f)
		finish := postgrestest.HoldInCallback(t, f.db.pool, func(pause func() error) error {
			_, err := db.UpdateRecovery(t.Context(), f.user, recovery.Options{}, func(account.User) (recovery.Change, error) {
				if err := pause(); err != nil {
					return recovery.Change{}, err
				}
				return f.recoveryChange(account.User{})
			})
			return err
		})
		stop := errors.New("sign-in stopped by the test")
		var seen string
		signedIn := postgrestest.Blocked(t, f.db.pool, func() error {
			_, err := db.StartSignIn(t.Context(), f.user, func(state session.SignInState) (session.SignInChange, error) {
				seen = state.PasswordHash.Reveal()
				return session.SignInChange{}, stop
			})
			return err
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
	saveCodeAttempt(t, f.conn, f.user.Int64(), fixtureTime)
	cleared := []string{
		"SELECT count(*) FROM transient.sessions WHERE user_id=$1",
		"SELECT count(*) FROM transient.sign_in_challenges WHERE user_id=$1",
		countAccountSignIns,
		"SELECT count(*) FROM user_totp WHERE user_id=$1",
		"SELECT count(*) FROM totp_backup_codes WHERE user_id=$1",
		countAccountCodes,
		"SELECT count(*) FROM transient.password_reset_links WHERE user_id=$1",
	}
	for _, query := range cleared {
		require.Positive(t, rowCount(t, f.conn, query, f.user.Int64()), "the fixture holds rows: %s", query)
	}
	foreign := recoverySnapshot(t, f.conn, f.otherUser.Int64())
	setupAttempts := rowCount(t, f.conn, countSetups)
	require.Positive(t, setupAttempts)

	_, err := db.UpdateRecovery(t.Context(), f.user, recovery.Options{}, f.recoveryChange)

	require.NoError(t, err)
	for _, query := range cleared {
		assert.Zero(t, rowCount(t, f.conn, query, f.user.Int64()), query)
	}
	assert.Equal(t, foreign, recoverySnapshot(t, f.conn, f.otherUser.Int64()))
	assert.Equal(t, setupAttempts, rowCount(t, f.conn, countSetups))
	assert.Equal(t, 1, savedNotices(t, f.conn), "the notice is saved with the recovery")
}

// removeSystemEmailOptions asks for a recovery that removes the settings too.
var removeSystemEmailOptions = recovery.Options{RemoveSystemEmail: true}

// insertSystemEmail saves settings as an administrator's save would.
func insertSystemEmail(t *testing.T, conn *pgx.Conn) {
	t.Helper()
	_, err := conn.Exec(t.Context(), "INSERT INTO system_email (host, port, security, from_address, from_name, saved_at, saved_by_user_id) VALUES ('smtp.example.com', 25, 'none', 'amplop@example.com', 'amplop', now(), (SELECT min(id) FROM users))")
	require.NoError(t, err)
}

// A recovery that also removes the system email settings does all of it or
// nothing: refused at any of its writes, or at commit, it returns an error that
// names the write, and the account, the settings, and every account's reset
// links stay.
func TestUpdateRecoveryRemovingSystemEmailRollsBack(t *testing.T) {
	const reject = " FOR EACH ROW EXECUTE FUNCTION reject_recovery()"
	for _, c := range []struct{ name, breaks, want string }{
		{"settings not locked", "ALTER TABLE system_email RENAME TO system_email_gone", `lock system email: ERROR: relation "system_email" does not exist`},
		{"settings", "CREATE TRIGGER reject_write BEFORE DELETE ON system_email" + reject, "remove system email: ERROR: recovery rejected"},
		{"counted test message", "CREATE TRIGGER reject_write BEFORE DELETE ON transient.attempts FOR EACH ROW WHEN (OLD.limit_name = 'test-message') EXECUTE FUNCTION reject_recovery()", "delete test-message attempts: ERROR: recovery rejected"},
		// The recovered account's own link passes: its delete comes before.
		{"another account's link", "CREATE TRIGGER reject_write BEFORE DELETE ON transient.password_reset_links FOR EACH ROW WHEN (OLD.email = 'other@example.com') EXECUTE FUNCTION reject_recovery()", "delete every reset link: ERROR: recovery rejected"},
		{"audit event", "CREATE TRIGGER reject_write BEFORE INSERT ON audit_events FOR EACH ROW WHEN (NEW.action = 'system-email-removed') EXECUTE FUNCTION reject_recovery()", "record system email removal: "},
		{"commit", "CREATE CONSTRAINT TRIGGER reject_write AFTER DELETE ON system_email DEFERRABLE INITIALLY DEFERRED" + reject, "ERROR: recovery rejected"},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given saved settings, and a database that refuses one write.
			f := newRecovery(t)
			db := recoveryStorage(t, f)
			insertSystemEmail(t, f.conn)
			require.NoError(t, reserveTestMessage(t, db, f.otherUser))
			account, other := recoverySnapshot(t, f.conn, f.user.Int64()), recoverySnapshot(t, f.conn, f.otherUser.Int64())
			settings, err := f.db.ReadSystemEmail(t.Context())
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), `CREATE FUNCTION reject_recovery() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'recovery rejected'; END $$`)
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), c.breaks)
			require.NoError(t, err)

			// When the administrator is recovered with the option.
			removed, err := db.UpdateRecovery(t.Context(), f.user, removeSystemEmailOptions, f.recoveryChange)

			// Then nothing changed.
			require.ErrorContains(t, err, c.want)
			assert.Nil(t, removed, "no settings are reported as removed")
			_, err = f.conn.Exec(t.Context(), "ALTER TABLE IF EXISTS system_email_gone RENAME TO system_email")
			require.NoError(t, err)
			kept, err := f.db.ReadSystemEmail(t.Context())
			require.NoError(t, err)
			assert.Equal(t, settings, kept)
			assert.Equal(t, account, recoverySnapshot(t, f.conn, f.user.Int64()))
			assert.Equal(t, other, recoverySnapshot(t, f.conn, f.otherUser.Int64()))
			assert.Equal(t, 1, rowCount(t, f.conn, countTestMessages))
			assert.Zero(t, savedNotices(t, f.conn))
		})
	}
}

// A test message that is being counted when a recovery removes the settings
// does not count afterwards: the recovery waits for it.
func TestUpdateRecoveryRemovingSystemEmailWaitsForTestMessage(t *testing.T) {
	// Given a test message of another account that holds the count's lock and is not saved yet.
	f := newRecovery(t)
	db := recoveryStorage(t, f)
	insertSystemEmail(t, f.conn)
	sender := adminSession(t, db, f.otherUser)
	finish := postgrestest.HoldInCallback(t, f.db.pool, func(pause func() error) error {
		return db.ReserveTestMessage(t.Context(), f.otherUser, sender, fixtureTime, func([]time.Time) (attemptlimit.Span, error) {
			return testMessageSpan, pause()
		})
	})

	// When the administrator is recovered with the option, and the test message
	// is saved while the recovery waits.
	recovered := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := db.UpdateRecovery(t.Context(), f.user, removeSystemEmailOptions, f.recoveryChange)
		return err
	}, "the recovery did not wait for the test message")
	require.NoError(t, finish())
	require.NoError(t, postgrestest.Receive(t, recovered))

	// Then none is left.
	assert.Zero(t, rowCount(t, f.conn, countTestMessages))
}

// A recovery returns every setting it removes but the password. A column added
// to system_email fails here until the delete and [recovery.RemovedSystemEmail]
// have it, or this test names it beside those that say nothing an operator
// types back: nothing else records what was removed. TestRemovedLine in
// identitycli holds the command's summary to that struct.
func TestUpdateRecoveryRemovedSystemEmailComplete(t *testing.T) {
	// Given saved settings with every column filled.
	f := newRecovery(t)
	db := recoveryStorage(t, f)
	_, err := f.conn.Exec(t.Context(), `INSERT INTO system_email (host, port, security, username, password_key_id, password_ciphertext, from_address, from_name, saved_at, saved_by_user_id)
		VALUES ('smtp.example.com', 587, 'starttls', 'mailer', '1', 'sealed', 'amplop@example.com', 'Mail', now(), $1)`, f.user.Int64())
	require.NoError(t, err)
	var saved map[string]any
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT to_jsonb(s) - '{id,password_key_id,password_ciphertext,tested_at,revision,saved_at,saved_by_user_id}'::text[] FROM system_email s").Scan(&saved))
	for column, value := range saved {
		require.NotEmpty(t, value, "fill the column %s, or its return proves nothing", column)
	}

	// When
	removed, err := db.UpdateRecovery(t.Context(), f.user, removeSystemEmailOptions, f.recoveryChange)

	// Then
	require.NoError(t, err)
	require.NotNil(t, removed)
	returned := map[string]any{
		"host": removed.Host, "port": float64(removed.Port), "security": string(removed.Security), "username": removed.Username,
		"from_address": removed.FromAddress, "from_name": removed.FromName,
	}
	assert.Equal(t, saved, returned)
}

// A reset link another transaction has saved but not committed ends too: the
// recovery waits for it.
func TestUpdateRecoveryRemovingSystemEmailWaitsForLinks(t *testing.T) {
	// Given a transaction that has saved another account's link.
	f := newRecovery(t)
	db := recoveryStorage(t, f)
	insertSystemEmail(t, f.conn)
	holder, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = holder.Exec(t.Context(), "INSERT INTO transient.password_reset_links (token_hash, user_id, email, created_at, expires_at) VALUES (sha256('uncommitted'), $1, 'other@example.com', $2, $2)", f.otherUser.Int64(), fixtureTime)
	require.NoError(t, err)

	// When the administrator is recovered with the option, and the link commits
	// while the recovery waits.
	recovered := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := db.UpdateRecovery(t.Context(), f.user, removeSystemEmailOptions, f.recoveryChange)
		return err
	}, "the recovery did not wait for the link")
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, recovered))

	// Then no link is left.
	assert.Zero(t, rowCount(t, f.conn, "SELECT count(*) FROM transient.password_reset_links"))
}

// A recovery whose context ends while it waits for a lock changes nothing.
func TestUpdateRecoveryRemovingSystemEmailCancelled(t *testing.T) {
	for _, c := range []struct{ name, lock, want string }{
		{"test messages", lockTestMessages, "lock test-message attempts: "},
		// It conflicts with the recovery's table lock alone, not with its row writes.
		{"reset links", "LOCK TABLE transient.password_reset_links IN ROW EXCLUSIVE MODE", "lock reset links: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a transaction that holds c's lock.
			f := newRecovery(t)
			db := recoveryStorage(t, f)
			insertSystemEmail(t, f.conn)
			before := recoverySnapshot(t, f.conn, f.user.Int64())
			holder, err := f.conn.Begin(t.Context())
			require.NoError(t, err)
			defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
			_, err = holder.Exec(t.Context(), c.lock)
			require.NoError(t, err)
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			recovered := postgrestest.Blocked(t, f.db.pool, func() error {
				_, err := db.UpdateRecovery(ctx, f.user, removeSystemEmailOptions, f.recoveryChange)
				return err
			}, "the recovery did not wait for the lock")

			// When the recovery's context ends.
			cancel()
			err = postgrestest.Receive(t, recovered)

			// Then it says what it waited for, and nothing changed.
			require.ErrorContains(t, err, c.want)
			require.NoError(t, holder.Commit(t.Context()))
			assert.Equal(t, before, recoverySnapshot(t, f.conn, f.user.Int64()))
			assert.Equal(t, 1, rowCount(t, f.conn, "SELECT count(*) FROM system_email"))
		})
	}
}
