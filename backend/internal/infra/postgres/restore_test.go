package postgres

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"testing/synctest"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// recordedAt is when these tests record a restore. It is long past, so a time
// taken from another clock shows.
var recordedAt = time.Date(2026, time.June, 1, 8, 30, 0, 123456000, time.UTC)

// preparedLine is what an update logs once it has prepared a restored
// database.
const preparedLine = `level=INFO msg="prepared the restored database: everyone has to sign in again, and links emailed before the restore no longer work"`

// poolBeforeUpdate returns a pool that [OpenBeforeUpdate] opens on the
// database at url, closed when the test ends.
func poolBeforeUpdate(t *testing.T, url string) *pgxpool.Pool {
	t.Helper()
	pool, err := OpenBeforeUpdate(t.Context(), databaseSettings(url), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return pool
}

// filledDatabase returns the URL of a migrated database, and a pool on it. It
// holds one row in every table of the schema transient, those outside it that
// these rows need, and a mailbox, so the tests see that mail stays.
func filledDatabase(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	url := postgrestest.Migrated(t)
	pool := poolBeforeUpdate(t, url)
	for _, statement := range []string{
		`INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', now())`,
		`INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at) SELECT '\x01', id, now(), now(), now() + interval '1 day' FROM users`,
		`INSERT INTO transient.sign_in_challenges (token_hash, user_id, expires_at) SELECT '\x02', id, now() + interval '1 day' FROM users`,
		`INSERT INTO user_totp (user_id, key_id, secret_ciphertext, started_at, session_id) SELECT user_id, 'key', '\x03', now(), id FROM transient.sessions`,
		`INSERT INTO transient.totp_waiting_backup_codes (user_id, code_hashes, token_hash, expires_at) SELECT user_id, ARRAY['hash'], sha256('token'), now() + interval '1 day' FROM user_totp`,
		`INSERT INTO transient.email_verification_links (token_hash, user_id, email, created_at, expires_at) SELECT '\x04', id, email, now(), now() + interval '1 day' FROM users`,
		`INSERT INTO transient.password_reset_links (token_hash, user_id, email, created_at, expires_at) SELECT '\x05', id, email, now(), now() + interval '1 day' FROM users`,
		`INSERT INTO transient.registration_links (token_hash, email, created_at, expires_at) VALUES ('\x06', 'member@example.com', now(), now() + interval '1 day')`,
		`INSERT INTO connected_accounts (user_id, provider, email, oauth_subject, refresh_token_key_id, refresh_token_ciphertext, created_at, color) SELECT id, 'gmail', email, 'subject', 'key', '\x07', now(), 1 FROM users`,
		`INSERT INTO sync_states (connected_account_id, status) SELECT id, 'waiting' FROM connected_accounts`,
		`INSERT INTO mailboxes (connected_account_id, provider_mailbox_id, name, made_by) SELECT id, 'INBOX', 'INBOX', 'provider' FROM connected_accounts`,
		`INSERT INTO transient.connect_states (state_hash, user_id, session_id, account_id, code_verifier, created_at, expires_at) SELECT '\x08', s.user_id, s.id, a.id, 'verifier', now(), now() + interval '1 day' FROM transient.sessions s, connected_accounts a`,
		`INSERT INTO transient.attempts (limit_name, subject, created_at, expires_at) SELECT 'totp', id::text, now(), now() + interval '1 day' FROM users`,
	} {
		_, err := pool.Exec(t.Context(), statement)
		require.NoError(t, err, statement)
	}

	for table, rows := range readRestoreState(t, pool).Transient {
		require.Equal(t, 1, rows, "give transient.%s a row above, so the tests see that a restore empties it", table)
	}
	return url, pool
}

// restoredDatabase is [filledDatabase] with a restore recorded at
// [recordedAt], which no update has met yet.
func restoredDatabase(t *testing.T) (string, *pgxpool.Pool) {
	t.Helper()
	url, pool := filledDatabase(t)
	require.NoError(t, RecordRestore(t.Context(), pool, recordedAt))
	return url, pool
}

// restoreState is what a recorded restore, and an update after it, change in a
// database, and what they must not.
type restoreState struct {
	Generation uuid.UUID
	RestoredAt *time.Time
	DataAsOf   *time.Time
	// Records holds the time of each recorded restore that waits.
	Records []time.Time
	// Events holds the time of each event database-restored that names nobody.
	Events []time.Time
	// Transient is the number of rows of each table of the schema transient.
	Transient map[string]int
	Users     int
	Mailboxes int
}

// readRestoreState reads the state of pool's database.
func readRestoreState(t *testing.T, pool *pgxpool.Pool) restoreState {
	t.Helper()
	state := restoreState{Transient: map[string]int{}}
	var err error
	state.Generation, err = Generation(t.Context(), pool)
	require.NoError(t, err)
	require.NoError(t, pool.QueryRow(t.Context(), `SELECT restored_at, data_as_of,
		ARRAY(SELECT recorded_at FROM recorded_restore),
		ARRAY(SELECT occurred_at FROM audit_events WHERE action = 'database-restored' AND actor_user_id IS NULL AND target_user_id IS NULL ORDER BY id),
		(SELECT count(*) FROM users), (SELECT count(*) FROM mailboxes)
		FROM database_generation`).Scan(&state.RestoredAt, &state.DataAsOf, &state.Records, &state.Events, &state.Users, &state.Mailboxes))

	rows, err := pool.Query(t.Context(), "SELECT tablename FROM pg_catalog.pg_tables WHERE schemaname = 'transient'")
	require.NoError(t, err)
	tables, err := pgx.CollectRows(rows, pgx.RowTo[string])
	require.NoError(t, err)
	require.NotEmpty(t, tables)
	for _, table := range tables {
		var count int
		require.NoError(t, pool.QueryRow(t.Context(), "SELECT count(*) FROM "+pgx.Identifier{"transient", table}.Sanitize()).Scan(&count))
		state.Transient[table] = count
	}
	return state
}

// requirePrepared checks that an update prepared the database of pool, whose
// state was before, after a restore recorded at [recordedAt].
func requirePrepared(t *testing.T, before restoreState, pool *pgxpool.Pool) {
	t.Helper()
	after := readRestoreState(t, pool)
	assert.NotEqual(t, before.Generation, after.Generation)
	assert.Equal(t, &recordedAt, after.RestoredAt)
	assert.Nil(t, after.DataAsOf, "the database holds no job run that would say it")
	assert.Empty(t, after.Records)
	assert.Equal(t, []time.Time{recordedAt}, after.Events)
	for table, rows := range after.Transient {
		assert.Zero(t, rows, "transient.%s still has rows", table)
	}
	assert.Equal(t, before.Users, after.Users)
	assert.Equal(t, before.Mailboxes, after.Mailboxes)
}

// A program does not run on a restored database that no update has prepared:
// neither way to open it for use does.
func TestOpenRestored(t *testing.T) {
	url, _ := restoredDatabase(t)
	for name, open := range openers {
		t.Run(name+" is refused", func(t *testing.T) {
			// When
			_, err := open(t.Context(), databaseSettings(url), "amplop test")

			// Then
			require.ErrorContains(t, err, "was restored, and amplop has not prepared it for use yet")
		})
	}
}

// A command that works before an update opens a database that [Open] refuses
// only for want of one, and changes nothing in it.
func TestOpenBeforeUpdate(t *testing.T) {
	t.Run("a restored database is opened", func(t *testing.T) {
		// Given
		url, pool := restoredDatabase(t)
		before := readRestoreState(t, pool)

		// When
		opened, err := OpenBeforeUpdate(t.Context(), databaseSettings(url), "amplop test")

		// Then
		require.NoError(t, err)
		defer opened.Close()
		assert.Equal(t, before, readRestoreState(t, opened))
	})

	t.Run("an empty database is opened", func(t *testing.T) {
		// Given
		url := postgrestest.Empty(t)

		// When
		opened, err := OpenBeforeUpdate(t.Context(), databaseSettings(url), "amplop test")

		// Then
		require.NoError(t, err)
		defer opened.Close()
		var tables int
		require.NoError(t, opened.QueryRow(t.Context(), "SELECT count(*) FROM pg_tables WHERE schemaname NOT IN ('pg_catalog', 'information_schema')").Scan(&tables))
		assert.Zero(t, tables)
	})

	t.Run("a database a later release keeps this one out of is refused", func(t *testing.T) {
		// Given
		url := postgrestest.Migrated(t)
		last := laterProgram(t, release{"v0.2.0", newestOf(t, thisProgram) + 1}, addFirst, addSecond)
		require.NoError(t, last.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard))

		// When
		_, err := OpenBeforeUpdate(t.Context(), databaseSettings(url), "amplop test")

		// Then
		require.ErrorContains(t, err, "needs amplop v0.2.0 or a later release")
	})

	t.Run("a first install a later release began is refused", func(t *testing.T) {
		// Given
		url := postgrestest.Migrated(t)
		_, err := connectAs(t, url, "test").Exec(t.Context(), "DELETE FROM oldest_program; INSERT INTO goose_db_version (version_id, is_applied) VALUES (1000000, true)")
		require.NoError(t, err)

		// When
		_, err = OpenBeforeUpdate(t.Context(), databaseSettings(url), "amplop test")

		// Then
		require.ErrorContains(t, err, "no release has finished updating the database")
	})
}

// An update after a recorded restore prepares the database for use: nobody
// stays signed in, no link still works, and what was handed out before can be
// told apart. Mail and accounts stay.
func TestMigrateRestored(t *testing.T) {
	for name, c := range map[string]struct {
		p program
		// change is made to the database before it is backed up.
		change string
	}{
		"a backup of this release is prepared": {thisProgram, "SELECT 1"},
		// The preparing fails unless the file is applied first.
		"a backup of an older release is updated, then prepared": {
			laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, "ALTER TABLE database_generation RENAME COLUMN older_name TO restored_at"),
			"ALTER TABLE database_generation RENAME COLUMN restored_at TO older_name; DROP SCHEMA dbos CASCADE",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a file that backed the release's database up, loaded after all
			// was lost.
			url, pool := filledDatabase(t)
			before := readRestoreState(t, pool)
			_, err := pool.Exec(t.Context(), c.change)
			require.NoError(t, err)
			restore := postgrestest.Backup(t, url)
			_, err = pool.Exec(t.Context(), "TRUNCATE users CASCADE")
			require.NoError(t, err)
			restore(t)
			require.NoError(t, RecordRestore(t.Context(), pool, recordedAt))
			var logs bytes.Buffer

			// When
			err = c.p.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, slog.New(slog.NewTextHandler(&logs, nil)))

			// Then
			require.NoError(t, err)
			assert.Contains(t, logs.String(), preparedLine)
			requirePrepared(t, before, pool)
			require.NoError(t, openAs(t, c.p, url))
		})
	}
}

// A database that was prepared after one restore is prepared after the next
// one too. A backup made after the first restore already holds a time and a
// generation of one.
func TestMigrateRestoredAgain(t *testing.T) {
	// Given
	url, pool := restoredDatabase(t)
	require.NoError(t, Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard))
	before := readRestoreState(t, pool)
	later := recordedAt.Add(24 * time.Hour)
	require.NoError(t, RecordRestore(t.Context(), pool, later))

	// When
	err := Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard)

	// Then
	require.NoError(t, err)
	after := readRestoreState(t, pool)
	assert.NotEqual(t, before.Generation, after.Generation)
	assert.Equal(t, &later, after.RestoredAt)
	assert.Equal(t, []time.Time{recordedAt, later}, after.Events)
	assert.Empty(t, after.Records)
}

// One backup restored twice gives two generations, so what was handed out after
// the first restore can be told apart after the second.
func TestMigrateRestoredSameBackup(t *testing.T) {
	// Given two databases restored from one backup.
	oneURL, one := restoredDatabase(t)
	otherURL, other := restoredDatabase(t)
	require.Equal(t, readRestoreState(t, one).Generation, readRestoreState(t, other).Generation)

	// When
	require.NoError(t, Migrate(t.Context(), databaseSettings(oneURL), []RestoreSteps{{}}, discard))
	require.NoError(t, Migrate(t.Context(), databaseSettings(otherURL), []RestoreSteps{{}}, discard))

	// Then
	assert.NotEqual(t, readRestoreState(t, one).Generation, readRestoreState(t, other).Generation)
}

// Two new installs have two generations, so a database made anew at the same
// address can be told from the one before it.
func TestMigrateFirstGeneration(t *testing.T) {
	// Given an install, and an empty database.
	install := poolBeforeUpdate(t, postgrestest.Migrated(t))
	url := postgrestest.Empty(t)

	// When
	err := Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard)

	// Then
	require.NoError(t, err)
	assert.NotEqual(t, readRestoreState(t, install).Generation, readRestoreState(t, poolBeforeUpdate(t, url)).Generation)
}

// A generation that cannot be read is an error, not a value that every such
// database would share.
func TestGenerationUnreadable(t *testing.T) {
	// Given a database without the row.
	pool := poolBeforeUpdate(t, postgrestest.Migrated(t))
	_, err := pool.Exec(t.Context(), "DELETE FROM database_generation")
	require.NoError(t, err)

	// When
	_, err = Generation(t.Context(), pool)

	// Then
	require.ErrorIs(t, err, pgx.ErrNoRows)
}

// An update of a database that nobody recorded a restore of leaves its
// generation, and signs nobody out.
func TestMigrateNotRestored(t *testing.T) {
	// Given
	url, pool := filledDatabase(t)
	before := readRestoreState(t, pool)
	var logs bytes.Buffer

	// When
	err := Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, slog.New(slog.NewTextHandler(&logs, nil)))

	// Then
	require.NoError(t, err)
	assert.Equal(t, before, readRestoreState(t, pool))
	assert.Nil(t, before.RestoredAt)
	assert.Empty(t, before.Events)
	assert.NotContains(t, logs.String(), "restored database")
}

// An older release that may run on a later one's database prepares it after a
// restore, and the new generation shows that to the later one.
func TestMigrateRestoredNewerDatabase(t *testing.T) {
	// Given a database that the next release updated, restored since.
	url, pool := filledDatabase(t)
	next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)
	require.NoError(t, next.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard))
	require.NoError(t, RecordRestore(t.Context(), pool, recordedAt))
	before := readRestoreState(t, pool)

	// When this release migrates it.
	err := Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard)

	// Then
	require.NoError(t, err)
	requirePrepared(t, before, pool)
}

// refuse returns the SQL that makes a change of a table fail, e.g. "DELETE ON
// users", with "refused by the test".
func refuse(change string) string {
	return trapped("CREATE FUNCTION trap.refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused by the test'; END $$; CREATE TRIGGER refuse BEFORE " + change + " FOR EACH ROW EXECUTE FUNCTION trap.refuse()")
}

// Preparing a restored database happens as a whole or not at all: wherever it
// fails, the database is as it was, the next update prepares it, and the error
// says what failed. The update has then not finished, so it keeps no release
// out either.
func TestMigrateRestoredFails(t *testing.T) {
	const refused = "refused by the test"
	// A program that also has an oldest release to raise, which it does last.
	p := thisProgram
	p.previous = release{"v0.1.0", newestOf(t, thisProgram)}
	for name, c := range map[string]struct{ change, want string }{
		"at the record, nothing changed":           {refuse("DELETE ON recorded_restore"), refused},
		"at a table of transient, nothing changed": {refuse("DELETE ON transient.sessions"), refused},
		"at the audit event, nothing changed":      {refuse("INSERT ON audit_events"), refused},
		"at the generation, nothing changed":       {refuse("UPDATE ON database_generation"), refused},
		"at the commit, nothing changed":           {trapped("CREATE FUNCTION trap.refuse() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused by the test'; END $$; CREATE CONSTRAINT TRIGGER refuse AFTER INSERT ON audit_events DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION trap.refuse()"), refused},
		// The list of transient's tables calls format, which these replace.
		"at asking for the list of tables, nothing changed": {trapped("CREATE PROCEDURE trap.format(text, name, name) LANGUAGE sql AS ''"), "format(unknown, name, name) is a procedure"},
		"at reading the list of tables, nothing changed":    {trapped("CREATE FUNCTION trap.format(text, name, name) RETURNS text LANGUAGE plpgsql AS $$ BEGIN RAISE 'refused by the test'; END $$"), refused},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			url, pool := restoredDatabase(t)
			before, oldest := readRestoreState(t, pool), savedState(t, url).oldest
			_, err := pool.Exec(t.Context(), c.change)
			require.NoError(t, err)
			var logs bytes.Buffer

			// When
			err = p.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, slog.New(slog.NewTextHandler(&logs, nil)))

			// Then
			require.ErrorContains(t, err, "prepare the restored database: ")
			require.ErrorContains(t, err, c.want)
			assert.Equal(t, before, readRestoreState(t, pool))
			assert.Equal(t, oldest, savedState(t, url).oldest)
			assert.NotContains(t, logs.String(), preparedLine)

			// And once the reason is gone, the next update prepares it.
			_, err = pool.Exec(t.Context(), "DROP SCHEMA trap CASCADE")
			require.NoError(t, err)
			require.NoError(t, p.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard))
			requirePrepared(t, before, pool)
		})
	}
}

// Only a program that knows what the areas do after a restore prepares the
// database: any other is refused, and changes nothing.
func TestMigrateRestoredNoSteps(t *testing.T) {
	// Given an update with a file to apply.
	url, pool := restoredDatabase(t)
	next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)
	before, saved := readRestoreState(t, pool), savedState(t, url)

	// When
	err := next.migrate(t.Context(), databaseSettings(url), nil, discard)

	// Then
	require.EqualError(t, err, `the database "`+pool.Config().ConnConfig.Database+`" was restored, and only amplop itself can prepare it for use: run amplop migrate, then this command again`)
	assert.Equal(t, before, readRestoreState(t, pool))
	assert.Equal(t, saved, savedState(t, url))
}

// copyRunsText is what a refusal tells the operator while a copy runs.
const copyRunsText = "another copy of amplop is still using this database. Stop amplop on every machine, then try again"

// holdCopyLock takes the copy lock on the database at url, as a copy whose
// connections show as name. The test ends with it let go.
func holdCopyLock(t *testing.T, url, name string) *HeldLock {
	t.Helper()
	lock, err := HoldCopyLock(t.Context(), databaseSettings(url), name)
	require.NoError(t, err)
	t.Cleanup(lock.Release)
	return lock
}

// While a copy runs on a restored database, an update refuses before it changes
// anything, its files included: the copy could still use what the update
// deletes, and run a job the update hands to another.
func TestMigrateRestoredWhileCopyRuns(t *testing.T) {
	// Given two copies that run, one that runs on another database, and an
	// update with a file to apply.
	url, pool := restoredDatabase(t)
	holdCopyLock(t, postgrestest.Migrated(t), "amplop api")
	first, second := holdCopyLock(t, url, "amplop api"), holdCopyLock(t, url, "amplop api")
	next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)
	before, saved := readRestoreState(t, pool), savedState(t, url)
	migrate := func() error { return next.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard) }

	// When
	whileBoth := migrate()
	first.Release()
	whileOne := migrate()

	// Then
	require.EqualError(t, whileBoth, copyRunsText)
	require.EqualError(t, whileOne, copyRunsText)
	assert.Equal(t, before, readRestoreState(t, pool))
	assert.Equal(t, saved, savedState(t, url))

	// And once the last one stopped, the update prepares it, beside another
	// program that holds a lock of two numbers, the halves of the copy lock's.
	second.Release()
	_, err := connectAs(t, url, "another program").Exec(t.Context(),
		"SELECT pg_advisory_lock((key >> 32)::integer, ((key << 32) >> 32)::integer) FROM hashtextextended($1, 0) key", copyLock)
	require.NoError(t, err)
	require.NoError(t, migrate())
	requirePrepared(t, before, pool)
}

// Copies that run keep no update waiting or refused that has no restore to
// prepare for: a second copy starts beside the first.
func TestMigrateWhileCopyRuns(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	holdCopyLock(t, url, "amplop api")
	next := laterProgram(t, release{"v0.1.0", newestOf(t, thisProgram)}, addFirst)

	// When
	err := next.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard)

	// Then
	require.NoError(t, err)
}

// amplop record-restore saves nothing while a copy runs, whatever name the
// operator gave its connections.
func TestConnectAndRecordRestoreWhileCopyRuns(t *testing.T) {
	for name, parameters := range map[string]string{
		"a copy under amplop's own name is seen":   "",
		"a copy under the operator's name is seen": "&application_name=amplop%20prod",
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			url, pool := filledDatabase(t)
			copied := holdCopyLock(t, url+parameters, "amplop api")
			before := readRestoreState(t, pool)

			// When
			_, err := ConnectAndRecordRestore(t.Context(), databaseSettings(url+parameters), "amplop record-restore", recordedAt)

			// Then
			require.EqualError(t, err, "nothing was saved: "+copyRunsText)
			assert.Equal(t, before, readRestoreState(t, pool))

			// And once it stopped, the restore is recorded.
			copied.Release()
			database, err := ConnectAndRecordRestore(t.Context(), databaseSettings(url+parameters), "amplop record-restore", recordedAt)
			require.NoError(t, err)
			assert.Equal(t, pool.Config().ConnConfig.Database, database)
			assert.Equal(t, []time.Time{recordedAt}, readRestoreState(t, pool).Records)
		})
	}
}

// A release that may not run on the database records the restore all the same.
// Its start then refuses and names the release that may, which finds the record
// and prepares the database.
func TestConnectAndRecordRestoreOtherRelease(t *testing.T) {
	// Given a restored database this release is too old for.
	url, pool := filledDatabase(t)
	later := laterProgram(t, release{"v0.2.0", newestOf(t, thisProgram) + 1}, addFirst, addSecond)
	require.NoError(t, later.migrate(t.Context(), databaseSettings(url), nil, discard))
	before := readRestoreState(t, pool)

	// When this release records the restore.
	_, err := ConnectAndRecordRestore(t.Context(), databaseSettings(url), "amplop record-restore", recordedAt)

	// Then
	require.NoError(t, err)
	assert.Equal(t, []time.Time{recordedAt}, readRestoreState(t, pool).Records)
	require.ErrorContains(t, Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard), "needs amplop v0.2.0 or a later release")

	// And the release that may run on it prepares it.
	require.NoError(t, later.migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard))
	requirePrepared(t, before, pool)
}

// amplop record-restore says why it could not ask the database: a restore
// nobody recorded would let waiting messages go out twice.
func TestConnectAndRecordRestoreFails(t *testing.T) {
	url := postgrestest.Migrated(t)
	// address is what the command is given, and change is made to the database.
	for name, c := range map[string]struct{ address, change, want string }{
		"an address that is none is refused":        {"postgres://%", "SELECT 1", "the database address is malformed"},
		"a database that is not there is named":     {strings.Replace(postgrestest.Address(url), "/test_", "/gone_", 1), "SELECT 1", "does not exist"},
		"a failed look for running copies is named": {postgrestest.Address(url), trapped("CREATE TABLE trap.pg_locks ()"), `nothing was saved: ERROR: column "locktype" does not exist`},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			conn := connectAs(t, url, "test")
			_, err := conn.Exec(t.Context(), c.change)
			require.NoError(t, err)
			settings := databaseSettings(url)
			settings.URL = c.address

			// When
			_, err = ConnectAndRecordRestore(t.Context(), settings, "amplop record-restore", recordedAt)

			// Then
			require.ErrorContains(t, err, c.want)
			var records int
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM recorded_restore").Scan(&records))
			assert.Zero(t, records)
		})
	}
}

// The preparing says so when it cannot open the job library, here since the
// update was stopped, and changes nothing.
func TestPrepareRestoredStopped(t *testing.T) {
	// Given
	url, pool := restoredDatabase(t)
	before := readRestoreState(t, pool)
	session := updateSession(t, url)
	ctx, stop := context.WithCancel(t.Context())
	stop()

	// When
	err := prepareRestored(ctx, session, []RestoreSteps{{}}, discard)

	// Then
	require.ErrorContains(t, err, "prepare the restored database: open the job library: ")
	require.ErrorContains(t, err, "context canceled")
	assert.Equal(t, before, readRestoreState(t, pool))
}

// The job library an area's steps were handed has ended once the update
// returned: a copy that starts goes on for as long as its process, and would
// keep it open.
func TestMigrateRestoredEndsJobs(t *testing.T) {
	// Given
	url, _ := restoredDatabase(t)
	var handed dbos.Context
	steps := []RestoreSteps{{Runs: func(_ context.Context, jobs dbos.Context) error {
		handed = jobs
		return jobs.Err()
	}}}

	// When
	err := Migrate(t.Context(), databaseSettings(url), steps, discard)

	// Then
	require.NoError(t, err)
	require.ErrorIs(t, handed.Err(), context.Canceled)
}

// An area that calls the job library inside the transaction for more than a
// save would wait for the update's one session for ever: the call ends after
// rowsJobsLimit, and the update with it.
//
// NOTE: DBOS's calls on one connection are from a run, not documented: this
// test and dbosutil's TestRestoreSettlesRuns go red when that changes.
func TestMigrateRestoredCallInRows(t *testing.T) {
	// Given
	url, pool := restoredDatabase(t)
	before := readRestoreState(t, pool)
	synctest.Test(t, func(t *testing.T) {
		var waited time.Duration
		var idleLimit time.Duration
		steps := []RestoreSteps{{Rows: func(ctx context.Context, tx pgx.Tx, jobs dbos.Context, _ Restore) error {
			if err := tx.QueryRow(ctx, "SELECT current_setting('idle_in_transaction_session_timeout')::interval").Scan(&idleLimit); err != nil {
				return err
			}
			began := time.Now() //nolint:forbidigo // The bubble's clock.
			_, err := dbos.ListWorkflows(jobs)
			waited = time.Since(began)
			return err
		}}}

		// When
		err := Migrate(t.Context(), databaseSettings(url), steps, discard)

		// Then
		require.ErrorContains(t, err, "prepare the restored database: ")
		assert.Equal(t, rowsJobsLimit, waited)
		assert.Less(t, rowsJobsLimit, idleLimit, "PostgreSQL would end the session first, and the error would not name the call")
	})
	assert.Equal(t, before, readRestoreState(t, pool))
}

// A restore recorded while an earlier record waits takes its place: that one
// may have come with the backup, and says when an older restore was.
func TestRecordRestoreAgain(t *testing.T) {
	// Given
	_, pool := restoredDatabase(t)
	later := recordedAt.Add(24 * time.Hour)

	// When
	err := RecordRestore(t.Context(), pool, later)

	// Then
	require.NoError(t, err)
	assert.Equal(t, []time.Time{later}, readRestoreState(t, pool).Records)
}

// A restore recorded while an update prepares the database after an earlier one
// is not lost with that one's record: it waits, and the next update prepares
// the database again.
func TestRecordRestoreDuringPreparing(t *testing.T) {
	// Given an update that stops while it empties the schema transient, at a
	// lock the test holds.
	url, pool := restoredDatabase(t)
	holder := connectAs(t, url, "holder")
	_, err := holder.Exec(t.Context(), `CREATE FUNCTION wait_for_test() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN PERFORM pg_advisory_xact_lock(1); RETURN OLD; END $$;
		CREATE TRIGGER wait_for_test BEFORE DELETE ON transient.sessions FOR EACH ROW EXECUTE FUNCTION wait_for_test();
		SELECT pg_advisory_lock(1)`)
	require.NoError(t, err)
	migrated := postgrestest.Blocked(t, holder, func() error { return Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard) }, "the update did not stop")
	later := recordedAt.Add(24 * time.Hour)

	// When
	recorded := postgrestest.Blocked(t, holder, func() error { return RecordRestore(t.Context(), pool, later) }, "the record did not wait for the update")
	_, err = holder.Exec(t.Context(), "SELECT pg_advisory_unlock(1)")
	require.NoError(t, err)

	// Then
	require.NoError(t, postgrestest.Receive(t, migrated, "the update did not end"))
	require.NoError(t, postgrestest.Receive(t, recorded, "the record was not saved"))
	assert.Equal(t, []time.Time{later}, readRestoreState(t, pool).Records)
	require.ErrorContains(t, openAs(t, thisProgram, url), "was restored, and amplop has not prepared it for use yet")

	// And the next update prepares it.
	require.NoError(t, Migrate(t.Context(), databaseSettings(url), []RestoreSteps{{}}, discard))
	assert.Equal(t, &later, readRestoreState(t, pool).RestoredAt)
	require.NoError(t, openAs(t, thisProgram, url))
}

// A restore is recorded only in a database that holds a backup of amplop, and
// any other is refused with what to do.
func TestRecordRestoreNoBackup(t *testing.T) {
	refusal := func(pool *pgxpool.Pool) string {
		return `the database "` + pool.Config().ConnConfig.Database + `" holds nothing a release of amplop saved: restore a backup of amplop into it first`
	}

	t.Run("an empty database is refused", func(t *testing.T) {
		// Given
		pool := poolBeforeUpdate(t, postgrestest.Empty(t))

		// When
		err := RecordRestore(t.Context(), pool, recordedAt)

		// Then
		require.EqualError(t, err, refusal(pool))
	})

	t.Run("another install further down the search path stays as it is", func(t *testing.T) {
		// Given an empty schema first in the path, and an install in public.
		url := postgrestest.Migrated(t)
		install := poolBeforeUpdate(t, url)
		_, err := install.Exec(t.Context(), "CREATE SCHEMA empty")
		require.NoError(t, err)
		before := readRestoreState(t, install)
		pool := poolBeforeUpdate(t, url+"&options=-c%20search_path%3Dempty,public")

		// When
		err = RecordRestore(t.Context(), pool, recordedAt)

		// Then
		require.EqualError(t, err, refusal(pool))
		assert.Equal(t, before, readRestoreState(t, install))
	})
}

// A record that could not be saved, e.g. because the operator stopped the
// command, is reported with the reason, not as an empty database.
func TestRecordRestoreStopped(t *testing.T) {
	// Given
	pool := poolBeforeUpdate(t, postgrestest.Migrated(t))
	ctx, stop := context.WithCancel(t.Context())
	stop()

	// When
	err := RecordRestore(ctx, pool, recordedAt)

	// Then
	require.ErrorIs(t, err, context.Canceled)
}

// A record the database refuses is reported: a command that said it was saved
// would let the sessions the restore brought back live on.
func TestRecordRestoreRefused(t *testing.T) {
	// Given
	pool := poolBeforeUpdate(t, postgrestest.Migrated(t))
	_, err := pool.Exec(t.Context(), refuse("INSERT ON recorded_restore"))
	require.NoError(t, err)

	// When
	err = RecordRestore(t.Context(), pool, recordedAt)

	// Then
	require.ErrorContains(t, err, "refused by the test")
}

// Each of the two tables holds at most one row, also for writes that skip
// amplop.
func TestRestoreTableChecks(t *testing.T) {
	for name, c := range map[string]struct{ statement, code, constraint string }{
		"a second generation is refused":                  {"INSERT INTO database_generation (generation) VALUES (gen_random_uuid())", uniqueViolation, "database_generation_pkey"},
		"a generation under another key is refused":       {"INSERT INTO database_generation (id, generation) VALUES (false, gen_random_uuid())", checkViolation, "database_generation_id_check"},
		"a recorded restore under another key is refused": {"INSERT INTO recorded_restore (id, recorded_at) VALUES (false, now())", checkViolation, "recorded_restore_id_check"},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			conn := migratedConn(t)

			// When
			_, err := conn.Exec(t.Context(), c.statement)

			// Then
			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, c.code, pgErr.Code)
			assert.Equal(t, c.constraint, pgErr.ConstraintName)
		})
	}
}
