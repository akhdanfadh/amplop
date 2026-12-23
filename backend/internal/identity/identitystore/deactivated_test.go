package identitystore

import (
	"crypto/sha256"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/members"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

const deactivatedPassword = "a long member password"

// deactivatedAccounts are a member who can sign in with [deactivatedPassword],
// the administrator who manages them, and the service that does.
type deactivatedAccounts struct {
	db      *DB
	conn    *pgx.Conn
	members *members.Service
	admin   int64
	member  int64
}

// newDeactivatedAccounts saves an administrator and an active member, with a
// confirmed factor when withTOTP is set, so their password sign-in asks for
// a code.
func newDeactivatedAccounts(t *testing.T, withTOTP bool) deactivatedAccounts {
	t.Helper()

	db, conn := setupStorage(t)
	f := deactivatedAccounts{
		db: db, conn: conn,
		members: members.New(db, microtime.Now),
	}
	// The accounts joined before a member a test registers at requestNow.
	joined := requestNow.Add(-time.Hour)
	require.NoError(t, conn.QueryRow(t.Context(),
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ('admin@example.com', 'unused', 'admin', $1) RETURNING id", joined).Scan(&f.admin))
	require.NoError(t, conn.QueryRow(t.Context(),
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ('member@example.com', $1, 'member', $2) RETURNING id",
		hashPassword(t, deactivatedPassword), joined).Scan(&f.member))
	if withTOTP {
		_, err := conn.Exec(t.Context(),
			"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at) VALUES ($1, '1', 'ciphertext', now(), now())", f.member)
		require.NoError(t, err)
	}
	return f
}

// setDeactivated saves the member's flag directly, keeping their sessions
// and challenges, as if a request read them just before a deactivation.
func (f deactivatedAccounts) setDeactivated(t *testing.T, deactivated bool) {
	t.Helper()

	_, err := f.conn.Exec(t.Context(),
		"UPDATE users SET deactivated_at = CASE WHEN $2 THEN now() END WHERE id = $1", f.member, deactivated)
	require.NoError(t, err)
}

// A request that passed the session check just before a deactivation
// changes nothing for the deactivated account: its TOTP writes report the
// account missing, which handlers answer as signed out.
// The flag is set directly, keeping the session such a request checked.
func TestDeactivatedWrites(t *testing.T) {
	f := newDeactivatedAccounts(t, true)
	live := session.State{
		TokenHash: sha256.Sum256([]byte("live")),
		CreatedAt: microtime.Now(), LastUsedAt: microtime.Now(), ExpiresAt: microtime.Now().Add(time.Hour),
	}
	insertSession(t, f.db.pool, memberid.From(f.member), live)
	f.setDeactivated(t, true)
	before := memberSnapshot(t, f.conn, f.member)
	called := func(t *testing.T) { t.Error("read state for a deactivated account") }

	for _, c := range []struct {
		name  string
		write func(t *testing.T) error
	}{
		{"start enrollment", func(t *testing.T) error {
			return f.db.UpdateTOTP(t.Context(), memberid.From(f.member), func(totp.Record) (totp.Change, error) {
				called(t)
				return totp.Change{}, nil
			})
		}},
		{"cancel enrollment", func(t *testing.T) error {
			return f.db.CancelTOTP(t.Context(), memberid.From(f.member), func(*totp.Factor) error {
				called(t)
				return nil
			})
		}},
		{"turn off", func(t *testing.T) error {
			return f.db.DisableTOTP(t.Context(), memberid.From(f.member), 0, func(totp.DisableState) error {
				called(t)
				return nil
			})
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			require.ErrorIs(t, c.write(t), account.ErrUserNotFound)
		})
	}

	assert.Equal(t, before, memberSnapshot(t, f.conn, f.member))
}
