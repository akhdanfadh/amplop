package identitystore

import (
	"errors"
	"testing"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/setup"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
)

const setupTestHash = "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ$ZVrRXqxlLcWfcXCnMyv0m4Rpvh/bnCi7"

func setupStorage(t *testing.T) (*DB, *pgx.Conn) {
	t.Helper()

	conn := migratedConn(t)
	pool, err := postgres.Open(t.Context(), databaseSettings(conn.Config().ConnString()), "amplop test")
	require.NoError(t, err)
	t.Cleanup(pool.Close)
	return New(pool, nil), conn
}

func countUsers(t *testing.T, conn *pgx.Conn) int64 {
	t.Helper()

	var count int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM users").Scan(&count))
	return count
}

// A claim holds the users table lock in a mode that still lets the status
// be read; that a second claim waits for it is held by the server test of
// concurrent claims.
func TestUpdateSetupLetsStatusRead(t *testing.T) {
	db, conn := setupStorage(t)
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		_, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
			return setup.Admin{Email: "first@example.com", PasswordHash: passwordhash.From(setupTestHash), CreatedAt: fixtureTime}, pause()
		})
		return err
	})

	var state setup.State
	err := postgrestest.NotBlocked(t, conn, func() (err error) {
		state, err = db.ReadSetup(t.Context())
		return err
	}, "status reads must remain available while claiming")

	require.NoError(t, err)
	assert.False(t, state.AdminExists)
	require.NoError(t, finish())
}

func TestUpdateSetupRejected(t *testing.T) {
	db, conn := setupStorage(t)
	rejected := errors.New("claim rejected")

	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(setupTestHash), CreatedAt: fixtureTime}, rejected
	})

	require.ErrorIs(t, err, rejected)
	assert.Zero(t, user)
	assert.Equal(t, int64(0), countUsers(t, conn))
}

// The insert succeeds, but a deferred trigger rejects commit. No returned
// user or saved row may survive, and a later claim must still work.
func TestUpdateSetupCommitFailure(t *testing.T) {
	db, conn := setupStorage(t)
	_, err := conn.Exec(t.Context(), `
		CREATE FUNCTION reject_setup() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'forced setup failure'; END $$;
		CREATE CONSTRAINT TRIGGER reject_setup AFTER INSERT ON users
		DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_setup();`)
	require.NoError(t, err)
	claim := func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(setupTestHash), CreatedAt: fixtureTime}, nil
	}

	user, err := db.UpdateSetup(t.Context(), claim)

	require.ErrorContains(t, err, "forced setup failure")
	assert.Zero(t, user)
	assert.Equal(t, int64(0), countUsers(t, conn))
	state, err := db.ReadSetup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, setup.State{}, state)

	_, err = conn.Exec(t.Context(), "DROP TRIGGER reject_setup ON users")
	require.NoError(t, err)
	user, err = db.UpdateSetup(t.Context(), claim)
	require.NoError(t, err)
	assert.Positive(t, user.ID.Int64())
	assert.Equal(t, int64(1), countUsers(t, conn))
}
