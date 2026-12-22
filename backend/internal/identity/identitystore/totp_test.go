package identitystore

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identityapi"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/infra/postgres"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// testKeyring is an encryption keyring with one fixed test key.
func testKeyring(t *testing.T) *encryption.Keyring {
	t.Helper()
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	return ring
}

// newIdentityAPI returns the kit with identity's operations, which ask
// services.
func newIdentityAPI(logger *slog.Logger, services identityapi.Services) *httpapi.API {
	api := httpapi.New(logger, services.Checker(), httpapi.Options{})
	identityapi.Register(api, services)
	return api
}

// saveFactor saves factor for userID through [DB.UpdateTOTP].
func saveFactor(ctx context.Context, db *DB, userID int64, factor totp.Factor) error {
	return db.UpdateTOTP(ctx, userID, func(totp.Record) (totp.Change, error) {
		return totp.Change{Factor: &factor}, nil
	})
}

// acceptPasswords is a password check that accepts every password.
type acceptPasswords struct{}

func (acceptPasswords) VerifyPassword(context.Context, account.User, sensitive.Text, netip.Addr) error {
	return nil
}

// readWaitingCodes returns userID's waiting backup-code set, nil when none.
func readWaitingCodes(t *testing.T, conn *pgx.Conn, userID int64) *totp.Waiting {
	t.Helper()
	waiting, err := readWaiting(t.Context(), sqlc.New(conn), userID)
	require.NoError(t, err)
	return waiting
}

// newTOTPService is the enrollment service on db at clock, accepting every
// password.
func newTOTPService(t *testing.T, db *DB, clock func() time.Time) *totp.Service {
	t.Helper()
	throttle := totp.NewThrottle(db, clock, slog.New(slog.DiscardHandler))
	return totp.NewService(db, testKeyring(t), acceptPasswords{}, totp.NewVerifier(clock), throttle, clock)
}

func TestTOTPEnrollmentStorage(t *testing.T) {
	db, conn := setupStorage(t)
	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('alice@example.com', 'unused', 'member', now()) RETURNING id").Scan(&id))
	require.Positive(t, id)
	ring := testKeyring(t)
	now := time.Unix(1_000_000, 0).UTC()
	clock := func() time.Time { return now }
	service := newTOTPService(t, db, clock)
	alice := account.User{ID: memberid.From(id), Email: "alice@example.com"}
	addr := netip.MustParseAddr("192.0.2.1")
	status, err := service.Status(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, totp.StateOff, status.State)

	first, err := service.Start(t.Context(), alice, "password", addr)
	require.NoError(t, err)
	factor, err := db.ReadTOTP(t.Context(), id)
	require.NoError(t, err)
	require.NotNil(t, factor)
	assert.NotContains(t, string(factor.Ciphertext), first.Secret)
	opened, err := ring.Open(factor.KeyID, factor.Ciphertext, "totp:"+fmt.Sprint(id))
	require.NoError(t, err)
	assert.Equal(t, first.Secret, opened.Reveal())
	assert.Nil(t, factor.ConfirmedAt)
	assert.Equal(t, int64(-1), factor.LastStep)
	assert.True(t, now.Equal(factor.StartedAt))
	status, err = service.Status(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StatePending}, status)

	// Continuing returns the saved secret and changes nothing.
	second, err := service.Start(t.Context(), alice, "password", addr)
	require.NoError(t, err)
	assert.Equal(t, first, second)
	unchanged, err := db.ReadTOTP(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, factor, unchanged)

	// An expired enrollment is replaced.
	now = now.Add(15 * time.Minute)
	status, err = service.Status(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, totp.StateExpired, status.State)
	third, err := service.Start(t.Context(), alice, "password", addr)
	require.NoError(t, err)
	assert.NotEqual(t, first.Secret, third.Secret)
	factor, err = db.ReadTOTP(t.Context(), id)
	require.NoError(t, err)
	opened, err = ring.Open(factor.KeyID, factor.Ciphertext, "totp:"+fmt.Sprint(id))
	require.NoError(t, err)
	assert.Equal(t, third.Secret, opened.Reveal())

	// A callback error rolls back a replacement.
	rejected := errors.New("replacement rejected")
	err = db.UpdateTOTP(t.Context(), id, func(totp.Record) (totp.Change, error) { return totp.Change{}, rejected })
	require.ErrorIs(t, err, rejected)
	unchanged, err = db.ReadTOTP(t.Context(), id)
	require.NoError(t, err)
	assert.Equal(t, factor, unchanged)

	_, err = conn.Exec(t.Context(), "UPDATE user_totp SET confirmed_at = now(), last_step = 12 WHERE user_id = $1", id)
	require.NoError(t, err)
	result, err := service.Start(t.Context(), alice, "password", addr)
	require.ErrorIs(t, err, totp.ErrAlreadyOn)
	assert.Empty(t, result)
	factor, err = db.ReadTOTP(t.Context(), id)
	require.NoError(t, err)
	require.NotNil(t, factor)
	assert.NotNil(t, factor.ConfirmedAt)
	assert.Equal(t, int64(12), factor.LastStep)
}

func TestTOTPWaitingCodesStorage(t *testing.T) {
	db, conn := setupStorage(t)
	alice := account.User{Email: "alice@example.com"}
	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'unused', 'member', now()) RETURNING id", alice.Email).Scan(&id))
	alice.ID = memberid.From(id)
	ring := testKeyring(t)
	now := time.Unix(59, 0).UTC()
	clock := func() time.Time { return now }
	service := newTOTPService(t, db, clock)
	keyID, ciphertext, err := ring.Seal(sensitive.NewText(confirmationSecret), "totp:"+fmt.Sprint(alice.ID))
	require.NoError(t, err)
	require.NoError(t, saveFactor(t.Context(), db, alice.ID.Int64(), totp.Factor{KeyID: keyID, Ciphertext: ciphertext, LastStep: -1, StartedAt: now}))

	codes, err := service.VerifyCode(t.Context(), alice.ID.Int64(), "287082")
	require.NoError(t, err)

	waiting := readWaitingCodes(t, conn, alice.ID.Int64())
	require.NotNil(t, waiting)
	require.Len(t, waiting.Hashes, 10)
	for i, code := range codes.Codes {
		require.NoError(t, totp.VerifyBackupCode(t.Context(), code, waiting.Hashes[i]))
	}
	copied, err := ring.Open(waiting.KeyID, waiting.Ciphertext, "totp-backup-codes:"+fmt.Sprint(alice.ID))
	require.NoError(t, err)
	assert.Equal(t, strings.Join(codes.Codes, "\n"), copied.Reveal())
	assert.True(t, now.Add(15*time.Minute).Equal(waiting.ExpiresAt))
	require.NoError(t, totp.VerifyWaiting(waiting, codes.Token, now))
	status, err := service.Status(t.Context(), alice.ID.Int64())
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StatePending, BackupCodesWaiting: true}, status)

	// Showing the codes again keeps them and replaces the token.
	again, err := service.ShowWaiting(t.Context(), alice, "password", netip.MustParseAddr("192.0.2.1"))
	require.NoError(t, err)
	assert.Equal(t, codes.Codes, again.Codes)
	shown := readWaitingCodes(t, conn, alice.ID.Int64())
	require.ErrorIs(t, totp.VerifyWaiting(shown, codes.Token, now), totp.ErrNotWaiting)
	require.NoError(t, totp.VerifyWaiting(shown, again.Token, now))
	assert.Equal(t, waiting.Hashes, shown.Hashes)

	// Cancelling removes the waiting codes with the enrollment.
	require.NoError(t, service.Cancel(t.Context(), alice.ID.Int64()))
	assert.Nil(t, readWaitingCodes(t, conn, alice.ID.Int64()))
}

func TestTOTPWaitingCodesBelongToTheirUser(t *testing.T) {
	db, conn := setupStorage(t)
	alice := backupCodeUser(t, conn, "alice@example.com")
	bob := backupCodeUser(t, conn, "bob@example.com")
	now := microtime.Now().UTC()
	waiting := totp.Waiting{Hashes: []string{"hash"}, KeyID: "1", Ciphertext: []byte("copy"), ExpiresAt: now}
	require.NoError(t, db.UpdateTOTP(t.Context(), alice, func(totp.Record) (totp.Change, error) {
		return totp.Change{WaitingWrite: totp.SaveWaiting, Waiting: &waiting}, nil
	}))

	assert.Nil(t, readWaitingCodes(t, conn, bob))
	require.NoError(t, db.UpdateTOTP(t.Context(), bob, func(current totp.Record) (totp.Change, error) {
		assert.Nil(t, current.Waiting)
		return totp.Change{WaitingWrite: totp.DeleteWaiting}, nil
	}))
	assert.NotNil(t, readWaitingCodes(t, conn, alice), "deleting is per user")
}

func TestTOTPWaitingCopyWhole(t *testing.T) {
	db, conn := setupStorage(t)
	alice := backupCodeUser(t, conn, "alice@example.com")
	now := microtime.Now().UTC()

	// A display copy is its key and ciphertext together, or neither.
	half := totp.Waiting{Hashes: []string{"hash"}, KeyID: "1", ExpiresAt: now}
	err := db.UpdateTOTP(t.Context(), alice, func(totp.Record) (totp.Change, error) {
		return totp.Change{WaitingWrite: totp.SaveWaiting, Waiting: &half}, nil
	})
	require.Error(t, err)
	assert.Nil(t, readWaitingCodes(t, conn, alice))

	none := totp.Waiting{Hashes: []string{"hash"}, ExpiresAt: now}
	require.NoError(t, db.UpdateTOTP(t.Context(), alice, func(totp.Record) (totp.Change, error) {
		return totp.Change{WaitingWrite: totp.SaveWaiting, Waiting: &none}, nil
	}))
	saved := readWaitingCodes(t, conn, alice)
	require.NotNil(t, saved)
	assert.Empty(t, saved.KeyID)
	assert.Empty(t, saved.Ciphertext)
}

func TestTOTPEnrollmentSerializes(t *testing.T) {
	db, conn := setupStorage(t)
	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('alice@example.com', 'unused', 'member', now()) RETURNING id").Scan(&id))
	require.Positive(t, id)
	finish := postgrestest.HoldInCallback(t, conn, func(pause func() error) error {
		return db.UpdateTOTP(t.Context(), id, func(current totp.Record) (totp.Change, error) {
			if current.Factor != nil {
				return totp.Change{}, errors.New("expected no factor")
			}
			return totp.Change{Factor: &totp.Factor{KeyID: "1", Ciphertext: []byte("first ciphertext"), LastStep: -1, StartedAt: fixtureTime}}, pause()
		})
	})
	secondDone := postgrestest.Blocked(t, conn, func() error {
		return db.UpdateTOTP(t.Context(), id, func(current totp.Record) (totp.Change, error) {
			if current.Factor == nil || string(current.Factor.Ciphertext) != "first ciphertext" {
				return totp.Change{}, errors.New("did not see committed factor")
			}
			return totp.Change{Factor: &totp.Factor{KeyID: "1", Ciphertext: []byte("second ciphertext"), LastStep: -1, StartedAt: fixtureTime}}, nil
		})
	})
	require.NoError(t, finish())
	require.NoError(t, <-secondDone)
	final, err := db.ReadTOTP(t.Context(), id)
	require.NoError(t, err)
	require.NotNil(t, final)
	assert.Equal(t, "second ciphertext", string(final.Ciphertext))
}

func TestTOTPUnknownUser(t *testing.T) {
	db, _ := setupStorage(t)
	err := db.UpdateTOTP(t.Context(), 123, func(totp.Record) (totp.Change, error) {
		t.Fatal("must not call update for an unknown user")
		return totp.Change{}, nil
	})
	require.ErrorIs(t, err, account.ErrUserNotFound)
}

func TestTOTPMigrationDown(t *testing.T) {
	url := postgrestest.Migrated(t)
	err := postgres.DownTo(t.Context(), databaseSettings(url), 4)
	require.NoError(t, err)
	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)

	// The waiting codes' migration goes down and up again, on an empty
	// schema: nothing is deployed, so no saved rows need carrying over.
	err = postgres.DownTo(t.Context(), databaseSettings(url), 31)
	require.NoError(t, err)
	err = postgres.Migrate(t.Context(), databaseSettings(url), discard)
	require.NoError(t, err)
}

func TestTOTPCommitFailure(t *testing.T) {
	db, conn := setupStorage(t)
	var id int64
	require.NoError(t, conn.QueryRow(t.Context(), "INSERT INTO users (email, password_hash, role, created_at) VALUES ('alice@example.com', 'unused', 'member', now()) RETURNING id").Scan(&id))
	require.Positive(t, id)
	_, err := conn.Exec(t.Context(), `
  CREATE FUNCTION reject_totp() RETURNS trigger LANGUAGE plpgsql AS
  $$ BEGIN RAISE EXCEPTION 'forced TOTP failure'; END $$;
  CREATE CONSTRAINT TRIGGER reject_totp AFTER INSERT ON user_totp
  DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_totp();`)
	require.NoError(t, err)
	service := newTOTPService(t, db, microtime.Now)
	result, err := service.Start(t.Context(), account.User{ID: memberid.From(id), Email: "alice@example.com"}, "password", netip.MustParseAddr("192.0.2.1"))
	require.ErrorContains(t, err, "forced TOTP failure")
	assert.Empty(t, result)
	factor, err := db.ReadTOTP(t.Context(), id)
	require.NoError(t, err)
	assert.Nil(t, factor)
}

func TestTOTPStatusBackupCodes(t *testing.T) {
	db, conn := setupStorage(t)
	alice := backupCodeUser(t, conn, "alice@example.com")
	bob := backupCodeUser(t, conn, "bob@example.com")
	service := newTOTPService(t, db, microtime.Now)
	queries := sqlc.New(conn)

	// Count rows, not hash contents; another user's codes must stay separate.
	_, err := conn.Exec(t.Context(), `INSERT INTO totp_backup_codes (user_id, code_hash)
 SELECT $1, 'unused-hash' FROM generate_series(1, 10)`, alice)
	require.NoError(t, err)
	require.NoError(t, queries.InsertTOTPBackupCode(t.Context(), sqlc.InsertTOTPBackupCodeParams{UserID: bob, CodeHash: "other-hash"}))

	status, err := service.Status(t.Context(), alice)
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StateOn, BackupCodesLeft: 10}, status)
	other, err := service.Status(t.Context(), bob)
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StateOn, BackupCodesLeft: 1}, other)

	// Committed consumption reduces the count without changing factor status.
	codes, err := queries.ReadTOTPBackupCodes(t.Context(), alice)
	require.NoError(t, err)
	require.Len(t, codes, 10)
	_, err = queries.ConsumeTOTPBackupCode(t.Context(), sqlc.ConsumeTOTPBackupCodeParams{UserID: alice, ID: codes[0].ID})
	require.NoError(t, err)
	status, err = service.Status(t.Context(), alice)
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StateOn, BackupCodesLeft: 9}, status)

	require.NoError(t, queries.DeleteTOTPBackupCodes(t.Context(), alice))
	status, err = service.Status(t.Context(), alice)
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StateOn}, status)

	// Pending and missing factors report no usable backup codes.
	_, err = conn.Exec(t.Context(), "UPDATE user_totp SET confirmed_at = NULL WHERE user_id = $1", bob)
	require.NoError(t, err)
	status, err = service.Status(t.Context(), bob)
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StatePending}, status)
	_, err = conn.Exec(t.Context(), "DELETE FROM user_totp WHERE user_id = $1", bob)
	require.NoError(t, err)
	status, err = service.Status(t.Context(), bob)
	require.NoError(t, err)
	assert.Equal(t, totp.Status{State: totp.StateOff}, status)
}
