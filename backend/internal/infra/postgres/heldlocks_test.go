package postgres

import (
	"context"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
)

// sessionSettings reads the settings that end a session PostgreSQL's client
// left: when its machine vanished, also while a statement runs, and when it
// left a transaction open.
const sessionSettings = `concat_ws(' ', current_setting('tcp_keepalives_idle'), current_setting('tcp_keepalives_interval'),
	current_setting('tcp_keepalives_count'), current_setting('tcp_user_timeout'), current_setting('client_connection_check_interval'),
	current_setting('idle_in_transaction_session_timeout'))`

// connectAs opens a session named name on the database at url, closed when the
// test ends.
func connectAs(t *testing.T, url, name string) *pgx.Conn {
	t.Helper()
	cfg, err := pgx.ParseConfig(url)
	require.NoError(t, err)
	cfg.RuntimeParams["application_name"] = name
	conn, err := pgx.ConnectConfig(t.Context(), cfg)
	require.NoError(t, err)
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// trapped returns the SQL that runs definitions, functions in a new schema
// trap, and makes every later session of the database find them before
// PostgreSQL's own functions of the same name. PostgreSQL searches its own
// schema first only when the search path does not name it
// (https://www.postgresql.org/docs/18/ddl-schemas.html, "The System Catalog
// Schema").
func trapped(definitions string) string {
	return "CREATE SCHEMA trap; " + definitions + `;
		DO $$ BEGIN EXECUTE format('ALTER DATABASE %I SET search_path = public, trap, pg_catalog', current_database()); END $$`
}

// The session that holds a lock for [HoldLock] is one PostgreSQL ends about
// half a minute after the machine at its other end vanished, so the lock is
// free again. On a system that has no limit on unacknowledged data, the session
// keeps that system's default. queries/heldlocks.sql says what the values do.
func TestHoldLockSettings(t *testing.T) {
	for name, c := range map[string]struct{ version, settings string }{
		"on Linux it limits unacknowledged data": {"PostgreSQL 18.7 on x86_64-pc-linux-musl, compiled by gcc", "20 5 3 35000 0 0"},
		"on macOS it leaves that limit out":      {"PostgreSQL 18.7 on aarch64-apple-darwin24.6.0, compiled by clang", "20 5 3 0 0 0"},
		"on a BSD it leaves that limit out":      {"PostgreSQL 18.7 on amd64-portbld-freebsd14.3, compiled by clang", "20 5 3 0 0 0"},
	} {
		t.Run(name, func(t *testing.T) {
			// Given
			url := postgrestest.Migrated(t)
			_, err := connectAs(t, url, "test").Exec(t.Context(), trapped("CREATE FUNCTION trap.version() RETURNS text LANGUAGE sql AS $$ SELECT '"+c.version+"' $$"))
			require.NoError(t, err)
			conn := connectAs(t, url, "holder")

			// When
			held, err := lockSession(t.Context(), conn, "amplop.test", heldAlone)

			// Then
			require.NoError(t, err)
			assert.True(t, held)
			var settings string
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT "+sessionSettings).Scan(&settings))
			assert.Equal(t, c.settings, settings)
		})
	}
}

// A session that PostgreSQL refuses the keepalives gets no lock: without them a
// vanished machine would keep it. The error is PostgreSQL's.
func TestHoldLockRefusedSettings(t *testing.T) {
	// Given
	url := postgrestest.Migrated(t)
	_, err := connectAs(t, url, "test").Exec(t.Context(), trapped(`CREATE FUNCTION trap.set_config(text, text, boolean) RETURNS text LANGUAGE plpgsql AS $$
		BEGIN RAISE 'refused by the test'; END $$`))
	require.NoError(t, err)

	// When
	held, err := lockSession(t.Context(), connectAs(t, url, "holder"), "amplop.test", heldAlone)

	// Then
	require.ErrorContains(t, err, "refused by the test")
	assert.False(t, held)
}

// A holder that lets its lock go asks PostgreSQL for it, in the form it took
// the lock in: behind a pooler PostgreSQL's session, and the lock with it, can
// outlive the holder's connection.
func TestHeldLockReleaseUnlocks(t *testing.T) {
	for name, c := range map[string]struct {
		hold func(Settings) (*HeldLock, error)
		want string
	}{
		"a name's lock is let go as one held alone": {
			func(settings Settings) (*HeldLock, error) {
				return HoldLock(t.Context(), settings, "holder", "amplop.test")
			}, "pg_advisory_unlock",
		},
		"a copy's lock is let go as one held shared": {
			func(settings Settings) (*HeldLock, error) {
				return HoldCopyLock(t.Context(), settings, "holder")
			}, "pg_advisory_unlock_shared",
		},
	} {
		t.Run(name, func(t *testing.T) {
			// Given a database that notes each call that let go of a lock.
			url := postgrestest.Migrated(t)
			conn := connectAs(t, url, "test")
			_, err := conn.Exec(t.Context(), trapped(`CREATE TABLE trap.unlocked (function text);
				CREATE FUNCTION trap.pg_advisory_unlock(id bigint) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
					IF pg_catalog.pg_advisory_unlock(id) THEN INSERT INTO trap.unlocked VALUES ('pg_advisory_unlock'); END IF; RETURN true;
				END $$;
				CREATE FUNCTION trap.pg_advisory_unlock_shared(id bigint) RETURNS boolean LANGUAGE plpgsql AS $$ BEGIN
					IF pg_catalog.pg_advisory_unlock_shared(id) THEN INSERT INTO trap.unlocked VALUES ('pg_advisory_unlock_shared'); END IF; RETURN true;
				END $$`))
			require.NoError(t, err)
			lock, err := c.hold(databaseSettings(url))
			require.NoError(t, err)

			// When
			lock.Release()

			// Then
			var unlocked []string
			require.NoError(t, conn.QueryRow(t.Context(), "SELECT array_agg(function) FROM trap.unlocked").Scan(&unlocked))
			assert.Equal(t, []string{c.want}, unlocked)
		})
	}
}
