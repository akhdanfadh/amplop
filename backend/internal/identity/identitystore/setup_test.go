package identitystore

import (
	"errors"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/setup"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
)

const (
	setupTestHash  = "$argon2id$v=19$m=64,t=1,p=1$c29tZXNhbHQ$ZVrRXqxlLcWfcXCnMyv0m4Rpvh/bnCi7"
	setupTestToken = "test-only-setup-token-for-postgres-tests"
)

type setupResult struct {
	user account.User
	err  error
}

func setupStorage(t *testing.T) (*DB, *pgx.Conn) {
	t.Helper()

	conn := migratedConn(t)
	pool, err := postgres.Open(t.Context(), conn.Config().ConnString(), "amplop test")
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

func TestUsersChecks(t *testing.T) {
	conn := migratedConn(t)
	const insert = "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'test hash', $2, now())"
	longest := strings.Repeat("a", 64) + "@" + strings.Repeat("b", 63) + "." + strings.Repeat("c", 63) + "." + strings.Repeat("d", 61)

	_, err := conn.Exec(t.Context(), insert, longest, "admin")
	require.NoError(t, err, "254-character email")
	_, err = conn.Exec(t.Context(), insert, "member@example.com", "member")
	require.NoError(t, err)

	cases := []struct {
		name, email, role string
	}{
		{"empty email", "", "admin"},
		{"short email", "a@", "admin"},
		{"long email", "a" + longest, "admin"},
		{"uppercase ASCII in email", "Other@example.com", "admin"},
		{"unknown role", "other@example.com", "owner"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := conn.Exec(t.Context(), insert, c.email, c.role)

			var pgErr *pgconn.PgError
			require.ErrorAs(t, err, &pgErr)
			assert.Equal(t, checkViolation, pgErr.Code)
		})
	}
}

// Emails are unique exactly.
func TestUsersEmailUnique(t *testing.T) {
	const uniqueViolation = "23505"
	conn := migratedConn(t)
	const insert = "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, $2, 'member', now())"
	_, err := conn.Exec(t.Context(), insert, "admin@example.com", setupTestHash)
	require.NoError(t, err)

	_, err = conn.Exec(t.Context(), insert, "admin@example.com", setupTestHash)

	var pgErr *pgconn.PgError
	require.ErrorAs(t, err, &pgErr)
	assert.Equal(t, uniqueViolation, pgErr.Code)
}

// Only ASCII letters must be lowercase, so non-ASCII case variants are
// different addresses.
func TestUsersEmailNonASCIICase(t *testing.T) {
	conn := migratedConn(t)
	const insert = "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, $2, 'member', now())"
	_, err := conn.Exec(t.Context(), insert, "élise@example.fr", setupTestHash)
	require.NoError(t, err)

	_, err = conn.Exec(t.Context(), insert, "Élise@example.fr", setupTestHash)

	require.NoError(t, err)
	assert.Equal(t, int64(2), countUsers(t, conn))
}

func TestUsersMigrationDown(t *testing.T) {
	const beforeUsersMigration = 1
	const exists = "SELECT to_regclass('public.users') IS NOT NULL"
	url := postgrestest.Migrated(t)
	conn, err := pgx.Connect(t.Context(), url)
	require.NoError(t, err)
	defer conn.Close(t.Context())

	err = postgres.DownTo(t.Context(), url, beforeUsersMigration)
	require.NoError(t, err)
	var present bool
	require.NoError(t, conn.QueryRow(t.Context(), exists).Scan(&present))
	assert.False(t, present)

	err = postgres.Migrate(t.Context(), url, discard)
	require.NoError(t, err)
	require.NoError(t, conn.QueryRow(t.Context(), exists).Scan(&present))
	assert.True(t, present)
}

func TestReadSetup(t *testing.T) {
	db, conn := setupStorage(t)
	const insert = "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, $2, $3, now())"

	state, err := db.ReadSetup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, setup.State{}, state)

	_, err = conn.Exec(t.Context(), insert, "member@example.com", setupTestHash, "member")
	require.NoError(t, err)
	state, err = db.ReadSetup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, setup.State{}, state, "a member does not finish setup")

	_, err = conn.Exec(t.Context(), insert, "admin@example.com", setupTestHash, "admin")
	require.NoError(t, err)
	state, err = db.ReadSetup(t.Context())
	require.NoError(t, err)
	assert.Equal(t, setup.State{AdminExists: true}, state)
}

func TestUpdateSetup(t *testing.T) {
	db, conn := setupStorage(t)
	setupAt := time.Date(2031, 5, 6, 7, 8, 9, 0, time.UTC)
	service := setup.NewService(db, setupTestToken, func() time.Time { return setupAt })

	user, err := service.Setup(t.Context(), setup.Input{
		Token: setupTestToken, Email: " ADMIN@Example.COM ", Password: "a long setup password",
	})

	require.NoError(t, err)
	require.Positive(t, user.ID.Int64())
	assert.Equal(t, "admin@example.com", user.Email)
	var email, hash, role string
	var createdAt time.Time
	err = conn.QueryRow(t.Context(), "SELECT email, password_hash, role, created_at FROM users WHERE id = $1", user.ID.Int64()).
		Scan(&email, &hash, &role, &createdAt)
	require.NoError(t, err)
	assert.Equal(t, user.Email, email)
	assert.Regexp(t, `^\$argon2id\$v=19\$`, hash)
	assert.Equal(t, "admin", role)
	assert.Equal(t, setupAt, createdAt.UTC())

	status, err := service.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, setup.StatusDone, status)
}

// Keep the first claim open and observe the second waiting on PostgreSQL's
// table lock. After commit, the second callback must see the new admin.
func TestUpdateSetupSerializes(t *testing.T) {
	db, conn := setupStorage(t)
	var first account.User
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) (err error) {
		first, err = db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
			return setup.Admin{Email: "first@example.com", PasswordHash: setupTestHash, CreatedAt: fixtureTime}, pause()
		})
		return err
	})

	var state setup.State
	err := postgrestest.NotBlocked(t, conn, func() (err error) {
		state, err = db.ReadSetup(t.Context())
		return err
	}, "status reads must remain available while claiming")
	require.NoError(t, err, "status reads must remain available while claiming")
	assert.False(t, state.AdminExists)

	var second account.User
	secondDone := postgrestest.Blocked(t, conn, func() (err error) {
		second, err = db.UpdateSetup(t.Context(), func(state setup.State) (setup.Admin, error) {
			if state.AdminExists {
				return setup.Admin{}, setup.ErrDone
			}
			return setup.Admin{Email: "second@example.com", PasswordHash: setupTestHash, CreatedAt: fixtureTime}, nil
		})
		return err
	}, "second claim did not wait on the table lock")

	require.NoError(t, finish())
	require.ErrorIs(t, <-secondDone, setup.ErrDone)
	assert.Equal(t, "first@example.com", first.Email)
	assert.Zero(t, second)
	assert.Equal(t, int64(1), countUsers(t, conn))
}

func TestSetupConcurrent(t *testing.T) {
	db, conn := setupStorage(t)
	service := setup.NewService(db, setupTestToken, microtime.Now)
	emails := []string{"first@example.com", "second@example.com"}
	results := make([]setupResult, len(emails))
	start := make(chan struct{})
	var wg sync.WaitGroup
	for i, email := range emails {
		wg.Go(func() {
			<-start
			results[i].user, results[i].err = service.Setup(t.Context(), setup.Input{
				Token: setupTestToken, Email: email, Password: "a long setup password",
			})
		})
	}

	close(start)
	waitFor(t, &wg, "a setup did not finish")

	winners := 0
	for _, result := range results {
		if result.err == nil {
			winners++
			assert.Positive(t, result.user.ID.Int64())
			continue
		}
		require.ErrorIs(t, result.err, setup.ErrDone)
		assert.Zero(t, result.user)
	}
	assert.Equal(t, 1, winners)
	assert.Equal(t, int64(1), countUsers(t, conn))
}

func TestUpdateSetupRejected(t *testing.T) {
	db, conn := setupStorage(t)
	rejected := errors.New("claim rejected")

	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: setupTestHash, CreatedAt: fixtureTime}, rejected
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
	service := setup.NewService(db, setupTestToken, microtime.Now)
	input := setup.Input{Token: setupTestToken, Email: "admin@example.com", Password: "a long setup password"}

	user, err := service.Setup(t.Context(), input)

	require.ErrorContains(t, err, "forced setup failure")
	assert.Zero(t, user)
	assert.Equal(t, int64(0), countUsers(t, conn))
	status, err := service.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, setup.StatusOpen, status)

	_, err = conn.Exec(t.Context(), "DROP TRIGGER reject_setup ON users")
	require.NoError(t, err)
	user, err = service.Setup(t.Context(), input)
	require.NoError(t, err)
	assert.Positive(t, user.ID.Int64())
	assert.Equal(t, int64(1), countUsers(t, conn))
}
