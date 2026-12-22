package identitystore

import (
	"crypto/sha256"
	"encoding/base64"
	"net/netip"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

func TestStartSignInPersistence(t *testing.T) {
	db, conn := setupStorage(t)
	accounts := account.New(db)
	const password = "a long sign-in password"
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(hashPassword(t, password)), CreatedAt: microtime.Now()}, nil
	})
	require.NoError(t, err)
	service := session.NewService(db, accounts, session.NewThrottle(db, microtime.Now), microtime.Now)
	addr := netip.MustParseAddr("192.0.2.1")
	for range 4 {
		issued, err := service.StartSignIn(t.Context(), "admin@example.com", sensitive.NewText("wrong password"), session.Device{Addr: addr})
		require.ErrorIs(t, err, account.ErrInvalidCredentials)
		assert.Zero(t, issued)
	}

	device := session.Device{UserAgent: "Mozilla/5.0 Firefox/131.0", Addr: addr}
	issued, err := service.StartSignIn(t.Context(), " \tADMIN@example.com\t", sensitive.NewText(password), device)

	require.NoError(t, err)
	assert.Equal(t, session.SignInStepComplete, issued.Step)
	raw, err := base64.RawURLEncoding.Strict().DecodeString(issued.Secret.Reveal())
	require.NoError(t, err)
	stored := readSession(t, db, sha256.Sum256(raw))
	assert.Equal(t, user.ID, stored.UserID)
	assert.Equal(t, device, stored.Device)
	assert.Equal(t, stored.CreatedAt, stored.LastUsedAt)
	assert.Equal(t, issued.ExpiresAt, stored.ExpiresAt)
	var count int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_attempts").Scan(&count))
	assert.Equal(t, int64(4), count, "success keeps earlier failures")

	_, err = service.StartSignIn(t.Context(), "admin@example.com", sensitive.NewText("wrong password"), session.Device{Addr: addr})
	require.ErrorIs(t, err, account.ErrInvalidCredentials)
	issued, err = service.StartSignIn(t.Context(), "admin@example.com", sensitive.NewText(password), session.Device{Addr: addr})
	require.ErrorIs(t, err, session.ErrThrottled)
	assert.Zero(t, issued)
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sessions").Scan(&count))
	assert.Equal(t, int64(1), count, "failures cannot create sessions")
}

// SignInFirstAdmin reads the new administrator's role under the sign-in lock
// and saves a session with enrollment access only.
func TestSignInFirstAdminPersistence(t *testing.T) {
	db, conn := setupStorage(t)
	accounts := account.New(db)
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "admin@example.com", PasswordHash: passwordhash.From(hashPassword(t, "a long sign-in password")), CreatedAt: microtime.Now()}, nil
	})
	require.NoError(t, err)
	now := time.Date(2026, time.October, 28, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time { return now }
	service := session.NewService(db, accounts, session.NewThrottle(db, clock), clock)
	device := session.Device{UserAgent: "setup browser", Addr: netip.MustParseAddr("192.0.2.1")}

	issued, err := service.SignInFirstAdmin(t.Context(), user.ID, device)

	require.NoError(t, err)
	raw, err := base64.RawURLEncoding.Strict().DecodeString(issued.Secret.Reveal())
	require.NoError(t, err)
	stored := readSession(t, db, sha256.Sum256(raw))
	assert.Equal(t, user.ID, stored.UserID)
	assert.Equal(t, device, stored.Device)
	assert.Equal(t, now.Add(15*time.Minute), stored.ExpiresAt)
	current, err := service.Current(t.Context(), issued.Secret)
	require.NoError(t, err)
	assert.Equal(t, access.Enrollment, current.Identity.Access)

	// Once the account is no longer an administrator, nothing is issued.
	_, err = conn.Exec(t.Context(), "UPDATE users SET role = 'member' WHERE id = $1", user.ID.Int64())
	require.NoError(t, err)
	_, err = service.SignInFirstAdmin(t.Context(), user.ID, device)
	require.ErrorIs(t, err, session.ErrNotFound)
	var count int64
	require.NoError(t, conn.QueryRow(t.Context(), "SELECT count(*) FROM sessions").Scan(&count))
	assert.Equal(t, int64(1), count)
}

func TestStartSignInExpiredSessions(t *testing.T) {
	f := newUserSessions(t)
	now := microtime.Now().UTC()
	expiry := session.Expiry{ExpiresBy: now, LastUsedBy: now.Add(-7 * 24 * time.Hour)}
	// f.expired is long idle; these rows sit on each side of both limits.
	row := func(name string, userID int64, lastUsed, expires time.Time) session.State {
		return f.insert(t, session.State{
			TokenHash: sha256.Sum256([]byte(name)), UserID: memberid.From(userID),
			CreatedAt: lastUsed, LastUsedAt: lastUsed, ExpiresAt: expires,
		})
	}
	live := now.Add(time.Hour)
	row("idle at limit", f.current.UserID.Int64(), expiry.LastUsedBy, live)
	idleUnder := row("idle under limit", f.current.UserID.Int64(), expiry.LastUsedBy.Add(time.Microsecond), live)
	row("lifetime at limit", f.current.UserID.Int64(), now, now)
	lifetimeUnder := row("lifetime under limit", f.current.UserID.Int64(), now, now.Add(time.Microsecond))
	foreignExpired := row("foreign expired", f.foreign.UserID.Int64(), expiry.LastUsedBy, live)
	issued := f.current
	issued.TokenHash = sha256.Sum256([]byte("issued"))
	issued.CreatedAt, issued.LastUsedAt = now, now

	err := f.db.StartSignIn(t.Context(), f.current.UserID, func(session.SignInState) (session.SignInChange, error) {
		return session.SignInChange{Step: session.SignInStepComplete, Session: issued, Expiry: expiry, Cutoff: now}, nil
	})

	require.NoError(t, err)
	require.NoError(t, f.db.pool.QueryRow(t.Context(), "SELECT id FROM sessions WHERE token_hash = $1", issued.TokenHash[:]).Scan(&issued.ID))
	assert.ElementsMatch(t, []uuid.UUID{f.current.ID, f.other.ID, idleUnder.ID, lifetimeUnder.ID, issued.ID}, f.ids(t, f.current.UserID.Int64()),
		"only rows at or past a limit are deleted")
	assert.ElementsMatch(t, []uuid.UUID{f.foreign.ID, foreignExpired.ID}, f.ids(t, f.foreign.UserID.Int64()),
		"another user's expired session is untouched")
}
