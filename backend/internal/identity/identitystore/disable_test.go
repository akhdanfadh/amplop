package identitystore

import (
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identityapi"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

func newTurnOff(t *testing.T) (*confirmationFixture, *totp.Disabler) {
	t.Helper()
	f, _ := newReplacement(t)
	_, err := f.conn.Exec(t.Context(), "UPDATE users SET role='member' WHERE id=$1", f.user.Int64())
	require.NoError(t, err)
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	clock := func() time.Time { return f.now }
	service := totp.NewDisabler(f.db, ring, totp.NewVerifier(clock), totp.NewThrottle(f.db, clock, slog.New(slog.DiscardHandler)))
	return f, service
}

func TestDisablePersistence(t *testing.T) {
	for _, code := range []string{"287082", "abcde-fghjk"} {
		t.Run(code, func(t *testing.T) {
			f, service := newTurnOff(t)
			queries := sqlc.New(f.conn)
			foreign, err := queries.ReadTOTPBackupCodes(t.Context(), f.otherUser.Int64())
			require.NoError(t, err)

			err = service.Disable(t.Context(), f.user, sensitive.NewText(code))

			require.NoError(t, err)
			factor, err := f.db.ReadTOTP(t.Context(), f.user)
			require.NoError(t, err)
			assert.Nil(t, factor)
			rows, err := queries.ReadTOTPBackupCodes(t.Context(), f.user.Int64())
			require.NoError(t, err)
			assert.Empty(t, rows)
			other, err := queries.ReadTOTPBackupCodes(t.Context(), f.otherUser.Int64())
			require.NoError(t, err)
			assert.Equal(t, foreign, other)
			assert.Equal(t, f.state, readSession(t, f.db, f.state.TokenHash))
			assert.Equal(t, f.other, readSession(t, f.db, f.other.TokenHash))
			assert.Equal(t, f.foreign, readSession(t, f.db, f.foreign.TokenHash))
			attempts, err := queries.ListTOTPAttempts(t.Context(), f.user.Int64())
			require.NoError(t, err)
			assert.Len(t, attempts, len(f.attemptIDs), "keep earlier failures")
		})
	}
}

func TestDisableAdmin(t *testing.T) {
	f, service := newTurnOff(t)
	_, err := f.conn.Exec(t.Context(), "UPDATE users SET role='admin' WHERE id=$1", f.user.Int64())
	require.NoError(t, err)

	err = service.Disable(t.Context(), f.user, sensitive.NewText("287082"))

	require.ErrorIs(t, err, totp.ErrDisableForbidden)
	factor, err := f.db.ReadTOTP(t.Context(), f.user)
	require.NoError(t, err)
	assert.Equal(t, f.factor, factor)
}

func TestDisableRollback(t *testing.T) {
	for _, c := range []struct{ name, trigger string }{
		{"backup deletion", "CREATE TRIGGER reject_write BEFORE DELETE ON totp_backup_codes FOR EACH ROW EXECUTE FUNCTION reject_turnoff()"},
		{"attempt cleanup", "CREATE TRIGGER reject_write BEFORE DELETE ON totp_attempts FOR EACH ROW EXECUTE FUNCTION reject_turnoff()"},
		{"commit", "CREATE CONSTRAINT TRIGGER reject_write AFTER DELETE ON user_totp DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_turnoff()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			f, service := newTurnOff(t)
			queries := sqlc.New(f.conn)
			old, err := queries.ReadTOTPBackupCodes(t.Context(), f.user.Int64())
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), `CREATE FUNCTION reject_turnoff() RETURNS trigger LANGUAGE plpgsql AS
   $$ BEGIN RAISE EXCEPTION 'forced turn-off failure'; END $$;`)
			require.NoError(t, err)
			_, err = f.conn.Exec(t.Context(), c.trigger)
			require.NoError(t, err)

			err = service.Disable(t.Context(), f.user, sensitive.NewText("abcde-fghjk"))

			require.ErrorContains(t, err, "forced turn-off failure")
			factor, err := f.db.ReadTOTP(t.Context(), f.user)
			require.NoError(t, err)
			assert.Equal(t, f.factor, factor)
			rows, err := queries.ReadTOTPBackupCodes(t.Context(), f.user.Int64())
			require.NoError(t, err)
			assert.Equal(t, old, rows, "rollback restores the matched backup code too")
			attempts, err := queries.ListTOTPAttempts(t.Context(), f.user.Int64())
			require.NoError(t, err)
			assert.Len(t, attempts, len(f.attemptIDs)+1)
		})
	}
}

func TestDisableParallel(t *testing.T) {
	for _, code := range []string{"287082", "abcde-fghjk"} {
		t.Run(code, func(t *testing.T) {
			f, service := newTurnOff(t)
			start, results := make(chan struct{}), make(chan error, 2)
			for range 2 {
				go func() { <-start; results <- service.Disable(t.Context(), f.user, sensitive.NewText(code)) }()
			}
			close(start)

			var accepted, rejected int
			for range 2 {
				err := postgrestest.Receive(t, results, "a disable did not finish")
				if errors.Is(err, totp.ErrNotOn) {
					rejected++
					continue
				}
				require.NoError(t, err)
				accepted++
			}
			assert.Equal(t, 1, accepted)
			assert.Equal(t, 1, rejected)
		})
	}
}

// A turn-off waits for a promotion in flight, and then reads the new role:
// an administrator's two-factor is never turned off because they were a
// member a moment before.
func TestDisableTOTPPromotion(t *testing.T) {
	// Given a member with two-factor on, whom a side transaction promotes.
	f := newMemberAccounts(t)
	_, err := f.conn.Exec(t.Context(), "INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at) VALUES ($1, '1', 'ciphertext', $2, $2)", f.member, fixtureTime)
	require.NoError(t, err)
	promotion, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer promotion.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = promotion.Exec(t.Context(), "UPDATE users SET role = 'admin' WHERE id = $1", f.member)
	require.NoError(t, err)

	// When they turn it off, and the promotion commits.
	var role account.Role
	disabled := postgrestest.Blocked(t, f.db.pool, func() error {
		return f.db.DisableTOTP(t.Context(), memberid.From(f.member), 0, func(state totp.DisableState) error {
			role = state.Role
			return totp.ErrDisableForbidden
		})
	}, "the turn-off did not wait for the promotion")
	require.NoError(t, promotion.Commit(t.Context()))

	// Then it was asked about an administrator, and its refusal keeps the
	// factor.
	require.ErrorIs(t, postgrestest.Receive(t, disabled, "the turn-off did not end"), totp.ErrDisableForbidden)
	assert.Equal(t, account.RoleAdmin, role)
	var kept bool
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT EXISTS (SELECT FROM user_totp WHERE user_id = $1)", f.member).Scan(&kept))
	assert.True(t, kept)
}

func TestDisableHTTP(t *testing.T) {
	for _, code := range []string{"287082", "abcde-fghjk"} {
		t.Run(code, func(t *testing.T) {
			f, disabler := newTurnOff(t)
			api := newIdentityAPI(slog.New(slog.DiscardHandler), identityapi.Services{
				Session: f.sessions, Disabler: disabler, TOTP: newTOTPService(t, f.db, microtime.Now),
			})
			request := httptest.NewRequest(http.MethodPost, "/api/v0/totp/disable", strings.NewReader(`{"code":"`+code+`"}`))
			request.Header.Set("Content-Type", "application/json")
			request.Header.Set("Origin", "http://example.com")
			// The fixture's session secret encodes 32 zero bytes.
			cookie := &http.Cookie{Name: "__Host-amplop-session", Value: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"}
			request.AddCookie(cookie)
			response := httptest.NewRecorder()

			api.Handler().ServeHTTP(response, request)

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.JSONEq(t, `{"data":{"status":"off","backupCodesLeft":0,"backupCodesWaiting":false}}`, response.Body.String())
			assert.Equal(t, "no-store", response.Header().Get("Cache-Control"))
			assert.Empty(t, response.Result().Cookies())

			// The same cookie still authorizes status reads after factor deletion.
			current := httptest.NewRequest(http.MethodGet, "/api/v0/totp", nil)
			current.AddCookie(cookie)
			status := httptest.NewRecorder()
			api.Handler().ServeHTTP(status, current)
			require.Equal(t, http.StatusOK, status.Code, status.Body.String())
			assert.JSONEq(t, response.Body.String(), status.Body.String())
		})
	}
}

func TestDisableHTTPAdmin(t *testing.T) {
	f, disabler := newTurnOff(t)
	_, err := f.conn.Exec(t.Context(), "UPDATE users SET role='admin' WHERE id=$1", f.user.Int64())
	require.NoError(t, err)
	api := newIdentityAPI(slog.New(slog.DiscardHandler), identityapi.Services{Session: f.sessions, Disabler: disabler})
	request := httptest.NewRequest(http.MethodPost, "/api/v0/totp/disable", strings.NewReader(`{"code":"287082"}`))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://example.com")
	request.AddCookie(&http.Cookie{Name: "__Host-amplop-session", Value: "AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"})
	response := httptest.NewRecorder()

	api.Handler().ServeHTTP(response, request)

	require.Equal(t, http.StatusForbidden, response.Code, response.Body.String())
	assert.Contains(t, response.Body.String(), `"type":"/api/v0/problems/totp-disable-forbidden"`)
	assert.Empty(t, response.Result().Cookies())
	factor, err := f.db.ReadTOTP(t.Context(), f.user)
	require.NoError(t, err)
	assert.Equal(t, f.factor, factor)
}
