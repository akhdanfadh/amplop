package identitystore

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identityapi"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/microtime"
	"amplop/internal/util/randomsecret"
)

func TestCancelEnrollmentStorage(t *testing.T) {
	f := newConfirmation(t)
	service := newTOTPService(t, f.db, microtime.Now)
	queries := sqlc.New(f.conn)
	foreign, err := f.db.ReadTOTP(t.Context(), f.foreign.UserID.Int64())
	require.NoError(t, err)
	foreignCodes, err := queries.ReadTOTPBackupCodes(t.Context(), f.foreign.UserID.Int64())
	require.NoError(t, err)

	// Repeating cancellation is harmless, including for an admin awaiting
	// setup, and removes the waiting codes.
	for range 2 {
		require.NoError(t, service.Cancel(t.Context(), f.state.UserID.Int64()))
		status, err := service.Status(t.Context(), f.state.UserID.Int64())
		require.NoError(t, err)
		assert.Equal(t, totp.Status{State: totp.StateOff}, status)
		assert.Nil(t, readWaitingCodes(t, f.conn, f.state.UserID.Int64()))
	}

	other, err := f.db.ReadTOTP(t.Context(), f.foreign.UserID.Int64())
	require.NoError(t, err)
	assert.Equal(t, foreign, other)
	otherCodes, err := queries.ReadTOTPBackupCodes(t.Context(), f.foreign.UserID.Int64())
	require.NoError(t, err)
	assert.Equal(t, foreignCodes, otherCodes)
	assert.Equal(t, f.state, readSession(t, f.db, f.state.TokenHash))
	assert.Equal(t, f.other, readSession(t, f.db, f.other.TokenHash))
	assert.Equal(t, f.foreign, readSession(t, f.db, f.foreign.TokenHash))
	attempts, err := queries.ListTOTPAttempts(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	assert.Len(t, attempts, len(f.attemptIDs), "cancellation neither verifies codes nor resets throttling")
}

func TestCancelConfirmedEnrollment(t *testing.T) {
	f := newConfirmation(t)
	_, err := f.sessions.FinishEnrollment(t.Context(), f.current, f.codes.Token, session.Device{})
	require.NoError(t, err)
	before, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	queries := sqlc.New(f.conn)
	codes, err := queries.ReadTOTPBackupCodes(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	require.Len(t, codes, 10)

	err = newTOTPService(t, f.db, microtime.Now).Cancel(t.Context(), f.state.UserID.Int64())

	require.ErrorIs(t, err, totp.ErrAlreadyOn)
	after, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	assert.Equal(t, before, after)
	afterCodes, err := queries.ReadTOTPBackupCodes(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	assert.Equal(t, codes, afterCodes)
}

func TestCancelEnrollmentRollback(t *testing.T) {
	t.Run("callback", func(t *testing.T) {
		f := newConfirmation(t)
		rejected := errors.New("cancel rejected")

		err := f.db.CancelTOTP(t.Context(), f.state.UserID.Int64(), func(*totp.Factor) error { return rejected })

		require.ErrorIs(t, err, rejected)
		assertPendingConfirmation(t, f)
	})

	t.Run("commit", func(t *testing.T) {
		f := newConfirmation(t)
		_, err := f.conn.Exec(t.Context(), `CREATE FUNCTION reject_cancel() RETURNS trigger LANGUAGE plpgsql AS
 $$ BEGIN RAISE EXCEPTION 'forced cancellation failure'; END $$;
 CREATE CONSTRAINT TRIGGER reject_cancel AFTER DELETE ON user_totp
 DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_cancel();`)
		require.NoError(t, err)

		err = newTOTPService(t, f.db, microtime.Now).Cancel(t.Context(), f.state.UserID.Int64())

		require.ErrorContains(t, err, "forced cancellation failure")
		assertPendingConfirmation(t, f)
	})
}

func TestCancelUnknownUser(t *testing.T) {
	db, _ := setupStorage(t)
	err := db.CancelTOTP(t.Context(), 123, func(*totp.Factor) error {
		t.Fatal("unknown owner must not reach the check")
		return nil
	})
	require.ErrorIs(t, err, account.ErrUserNotFound)
}

func TestCancelSeesConfirmation(t *testing.T) {
	f := newConfirmation(t)
	tx, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer tx.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = tx.Exec(t.Context(), "SELECT id FROM users WHERE id=$1 FOR UPDATE", f.state.UserID.Int64())
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), "UPDATE user_totp SET confirmed_at=now(), last_step=1 WHERE user_id=$1", f.state.UserID.Int64())
	require.NoError(t, err)

	service := newTOTPService(t, f.db, microtime.Now)
	// Cancellation must wait for confirmation's owner lock, then read its commit.
	results := postgrestest.Blocked(t, f.db.pool, func() error { return service.Cancel(t.Context(), f.state.UserID.Int64()) })
	require.NoError(t, tx.Commit(t.Context()))
	require.ErrorIs(t, <-results, totp.ErrAlreadyOn)
	factor, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	require.NotNil(t, factor)
	assert.NotNil(t, factor.ConfirmedAt)
}

func TestCancelBeforeConfirmation(t *testing.T) {
	f := newConfirmation(t)
	finish := postgrestest.HoldInCallback(t, f.db.pool, func(pause func() error) error {
		return f.db.CancelTOTP(t.Context(), f.state.UserID.Int64(), func(current *totp.Factor) error {
			if current == nil || current.ConfirmedAt != nil {
				return errors.New("expected pending enrollment")
			}
			return pause()
		})
	})
	confirmed := postgrestest.Blocked(t, f.db.pool, func() error {
		_, err := f.sessions.FinishEnrollment(t.Context(), f.current, f.codes.Token, session.Device{})
		return err
	})

	require.NoError(t, finish())
	require.ErrorIs(t, <-confirmed, totp.ErrNotPending)
	factor, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	assert.Nil(t, factor)
	assert.Equal(t, f.state, readSession(t, f.db, f.state.TokenHash))
}

func TestCancelEnrollmentHTTP(t *testing.T) {
	for _, role := range []account.Role{account.RoleMember, account.RoleAdmin} {
		t.Run(string(role), func(t *testing.T) {
			f := newConfirmation(t)
			_, err := f.conn.Exec(t.Context(), "UPDATE users SET role=$1 WHERE id=$2", string(role), f.state.UserID.Int64())
			require.NoError(t, err)
			api := newIdentityAPI(slog.New(slog.DiscardHandler), identityapi.Services{
				Session: f.sessions, TOTP: newTOTPService(t, f.db, microtime.Now),
			})
			cookie := &http.Cookie{Name: "__Host-amplop-session", Value: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}

			for range 2 {
				request := httptest.NewRequest(http.MethodDelete, "/api/v0/totp/enrollment", nil)
				request.Header.Set("Origin", "http://example.com")
				request.AddCookie(cookie)
				response := httptest.NewRecorder()
				api.Handler().ServeHTTP(response, request)

				require.Equal(t, http.StatusOK, response.Code, response.Body.String())
				assert.JSONEq(t, `{"data":{"status":"off","backupCodesLeft":0,"backupCodesWaiting":false}}`, response.Body.String())
				assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
				assert.Empty(t, response.Result().Cookies())
			}

			// The same cookie still reads status, now without a pending enrollment.
			request := httptest.NewRequest(http.MethodGet, "/api/v0/totp", nil)
			request.AddCookie(cookie)
			response := httptest.NewRecorder()
			api.Handler().ServeHTTP(response, request)
			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.JSONEq(t, `{"data":{"status":"off","backupCodesLeft":0,"backupCodesWaiting":false}}`, response.Body.String())
			assert.Equal(t, f.state, readSession(t, f.db, f.state.TokenHash))
			assert.Equal(t, f.other, readSession(t, f.db, f.other.TokenHash))
		})
	}
}

func TestCancelConfirmedHTTP(t *testing.T) {
	f := newConfirmation(t)
	confirmed, err := f.sessions.FinishEnrollment(t.Context(), f.current, f.codes.Token, session.Device{})
	require.NoError(t, err)
	queries := sqlc.New(f.conn)
	before, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	codes, err := queries.ReadTOTPBackupCodes(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	require.Len(t, codes, 10)
	api := newIdentityAPI(slog.New(slog.DiscardHandler), identityapi.Services{
		Session: f.sessions, TOTP: newTOTPService(t, f.db, microtime.Now),
	})
	hash, err := randomsecret.Hash(confirmed.Secret)
	require.NoError(t, err)
	saved := readSession(t, f.db, hash)
	request := httptest.NewRequest(http.MethodDelete, "/api/v0/totp/enrollment", nil)
	request.Header.Set("Origin", "http://example.com")
	request.AddCookie(&http.Cookie{Name: "__Host-amplop-session", Value: confirmed.Secret.Reveal()})
	response := httptest.NewRecorder()

	api.Handler().ServeHTTP(response, request)

	require.Equal(t, http.StatusConflict, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/totp-already-on"`)
	assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
	assert.Empty(t, response.Result().Cookies())
	after, err := f.db.ReadTOTP(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	assert.Equal(t, before, after)
	afterCodes, err := queries.ReadTOTPBackupCodes(t.Context(), f.state.UserID.Int64())
	require.NoError(t, err)
	assert.Equal(t, codes, afterCodes)
	assert.Equal(t, saved, readSession(t, f.db, hash))
}
