package identitystore

import (
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/pquerna/otp/hotp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/identity/identityapi"
	"amplop/internal/identity/identitystore/sqlc"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/infra/httpapi"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/util/access"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// The code step waits for another transaction that holds the member's row,
// and then decides from what that one left: a challenge that is gone ends
// it, and a backup code used meanwhile is no longer one of the member's, so
// one code signs in once, whatever the challenge.
func TestCompleteSignInWaitsForMember(t *testing.T) {
	const usedCode, unusedCode = "hash of the used code", "hash of the unused code"
	stopped := errors.New("sign-in stopped by the test")
	for _, c := range []struct {
		name, meanwhile string
		want            error
		// codes are the hashes of the backup codes update is handed, nil when
		// it is never called.
		codes []string
	}{
		{"challenge gone", "DELETE FROM sign_in_challenges WHERE user_id = $1", session.ErrNotFound, nil},
		{"backup code used", "DELETE FROM totp_backup_codes WHERE user_id = $1 AND code_hash = '" + usedCode + "'", stopped, []string{unusedCode}},
	} {
		t.Run(c.name, func(t *testing.T) {
			// Given a member with a challenge and two backup codes, whose row
			// a side transaction holds.
			f := newMemberAccounts(t)
			challenge := sha256.Sum256([]byte("the member's challenge"))
			for _, row := range []struct {
				sql  string
				args []any
			}{
				{"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at) VALUES ($1, '1', 'ciphertext', $2, $2)", []any{f.member, fixtureTime}},
				{"INSERT INTO totp_backup_codes (user_id, code_hash) VALUES ($1, $2), ($1, $3)", []any{f.member, usedCode, unusedCode}},
				{"INSERT INTO sign_in_challenges (token_hash, user_id, expires_at) VALUES ($1, $2, $3)", []any{challenge[:], f.member, fixtureTime}},
			} {
				_, err := f.conn.Exec(t.Context(), row.sql, row.args...)
				require.NoError(t, err, row.sql)
			}
			holder, err := f.conn.Begin(t.Context())
			require.NoError(t, err)
			defer holder.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
			_, err = holder.Exec(t.Context(), "SELECT id FROM users WHERE id = $1 FOR UPDATE", f.member)
			require.NoError(t, err)

			// When the code step runs, and the holder commits its change.
			var codes []string
			completed := postgrestest.Blocked(t, f.db.pool, func() error {
				return f.db.CompleteSignIn(t.Context(), memberid.From(f.member), challenge, func(state session.CodeSignInState) (session.CodeSignInChange, error) {
					for _, code := range state.BackupCodes {
						codes = append(codes, code.Hash)
					}
					return session.CodeSignInChange{}, stopped
				})
			}, "the code step did not wait for the member's row")
			_, err = holder.Exec(t.Context(), c.meanwhile, f.member)
			require.NoError(t, err)
			require.NoError(t, holder.Commit(t.Context()))

			// Then it saw the member as the holder left them.
			require.ErrorIs(t, postgrestest.Receive(t, completed, "the code step did not end"), c.want)
			assert.Equal(t, c.codes, codes)
		})
	}
}

const codeSignInPassword = "a long sign-in password"

type codeFixture struct {
	db       *DB
	conn     *pgx.Conn
	sessions *session.Service
	codes    *session.CodeSignIn
	api      *httpapi.API
	userID   int64
	now      time.Time
	code     string
}

func newCodeFixture(t *testing.T) *codeFixture {
	t.Helper()
	db, conn := setupStorage(t)
	accounts := account.New(db)
	user, err := db.UpdateSetup(t.Context(), func(setup.State) (setup.Admin, error) {
		return setup.Admin{Email: "alice@example.com", PasswordHash: passwordhash.From(hashPassword(t, codeSignInPassword)), CreatedAt: microtime.Now()}, nil
	})
	require.NoError(t, err)
	f := &codeFixture{db: db, conn: conn, userID: user.ID.Int64(), now: microtime.Now().UTC()}
	clock := func() time.Time { return f.now }
	ring, err := encryption.New("1:AQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQEBAQE=")
	require.NoError(t, err)
	id, ciphertext, err := ring.Seal(sensitive.NewText(confirmationSecret), "totp:"+strconv.FormatInt(user.ID.Int64(), 10))
	require.NoError(t, err)
	require.NoError(t, saveFactor(t.Context(), db, user.ID.Int64(), totp.Factor{KeyID: id, Ciphertext: ciphertext, ConfirmedAt: &f.now, LastStep: -1, StartedAt: f.now}))
	require.NoError(t, sqlc.New(conn).InsertTOTPBackupCode(t.Context(), sqlc.InsertTOTPBackupCodeParams{UserID: user.ID.Int64(), CodeHash: hashPassword(t, "ABCDEFGHJK")}))
	f.code, err = hotp.GenerateCode(confirmationSecret, uint64(f.now.Unix()/30))
	require.NoError(t, err)
	logger := slog.New(slog.DiscardHandler)
	f.sessions = session.NewService(db, accounts, session.NewThrottle(db, clock), clock)
	f.codes = session.NewCodeSignIn(db, ring, totp.NewVerifier(clock), totp.NewThrottle(db, clock, logger), clock)
	f.api = newIdentityAPI(logger, identityapi.Services{Session: f.sessions, CodeSignIn: f.codes})
	return f
}

// newIdentityAPI returns the kit with identity's operations, which ask
// services.
func newIdentityAPI(logger *slog.Logger, services identityapi.Services) *httpapi.API {
	api := httpapi.New(logger, services.Checker(), httpapi.Options{})
	identityapi.Register(api, services)
	return api
}

func startCodeSignIn(t *testing.T, f *codeFixture) session.SignedIn {
	t.Helper()
	result, err := f.sessions.StartSignIn(t.Context(), "alice@example.com", sensitive.NewText(codeSignInPassword), session.Device{Addr: netip.MustParseAddr("192.0.2.1")})
	require.NoError(t, err)
	require.Equal(t, session.SignInStepTOTP, result.Step)
	return result
}

func codePost(f *codeFixture, path, body string, cookie *http.Cookie) *httptest.ResponseRecorder {
	request := httptest.NewRequest(http.MethodPost, "/api/v0"+path, strings.NewReader(body))
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Origin", "http://example.com")
	// Each step names its own browser, so tests can tell which one a session kept.
	request.Header.Set("User-Agent", "browser for "+path)
	if cookie != nil {
		request.AddCookie(cookie)
	}
	response := httptest.NewRecorder()
	f.api.Handler().ServeHTTP(response, request)
	return response
}

func TestCodeSignInHTTP(t *testing.T) {
	f := newCodeFixture(t)
	idle := f.now.Add(-8 * 24 * time.Hour)
	require.NoError(t, f.db.InsertSession(t.Context(), session.State{
		TokenHash: sha256.Sum256([]byte("abandoned")), UserID: memberid.From(f.userID),
		CreatedAt: idle, LastUsedAt: idle, ExpiresAt: idle.Add(30 * 24 * time.Hour),
	}))

	password := codePost(f, "/sessions", `{"email":"alice@example.com","password":"a long sign-in password"}`, nil)

	require.Equal(t, http.StatusCreated, password.Code, password.Body.String())
	assert.JSONEq(t, `{"data":{"step":"totp"}}`, password.Body.String())
	assert.Equal(t, "no-store", password.Header().Get("Cache-Control"))
	cookies := password.Result().Cookies()
	require.Len(t, cookies, 2)
	challenge := cookies[0]
	assert.Equal(t, "__Host-amplop-challenge", challenge.Name)
	assert.Positive(t, challenge.MaxAge)
	assert.True(t, challenge.Secure)
	assert.True(t, challenge.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, challenge.SameSite)
	assert.Negative(t, cookies[1].MaxAge)
	_, err := f.sessions.Current(t.Context(), sensitive.NewText(challenge.Value))
	require.ErrorIs(t, err, session.ErrUnauthenticated, "a challenge cannot authorize a session")

	wrong := codePost(f, "/sessions/totp", `{"code":"wrong"}`, challenge)
	require.Equal(t, http.StatusUnprocessableEntity, wrong.Code, wrong.Body.String())
	assert.Contains(t, wrong.Body.String(), `"location":"body.code"`)
	assert.Empty(t, wrong.Result().Cookies())
	completed := codePost(f, "/sessions/totp", `{"code":"`+f.code+`"}`, challenge)
	require.Equal(t, http.StatusCreated, completed.Code, completed.Body.String())
	assert.JSONEq(t, `{"data":{"step":"complete"}}`, completed.Body.String())
	cookies = completed.Result().Cookies()
	require.Len(t, cookies, 2)
	assert.Equal(t, "__Host-amplop-session", cookies[0].Name)
	assert.Negative(t, cookies[1].MaxAge)
	current, err := f.sessions.Current(t.Context(), sensitive.NewText(cookies[0].Value))
	require.NoError(t, err)
	assert.Equal(t, f.userID, current.Identity.User.ID.Int64())
	assert.Equal(t, access.Admin, current.Identity.Access)
	assert.False(t, current.Identity.TOTPRequired)
	assert.NotContains(t, completed.Body.String(), cookies[0].Value)
	raw, err := base64.RawURLEncoding.Strict().DecodeString(cookies[0].Value)
	require.NoError(t, err)
	stored := readSession(t, f.db, sha256.Sum256(raw))
	assert.Equal(t, session.Device{UserAgent: "browser for /sessions/totp", Addr: netip.MustParseAddr("192.0.2.1")}, stored.Device,
		"the session keeps the code request's details")
	sessions, err := f.db.ReadUserSessions(t.Context(), memberid.From(f.userID))
	require.NoError(t, err)
	require.Len(t, sessions, 1, "completing sign-in deleted the expired session")
	assert.Equal(t, stored.TokenHash, sessions[0].TokenHash)

	reused := codePost(f, "/sessions/totp", `{"code":"`+f.code+`"}`, challenge)
	require.Equal(t, http.StatusUnauthorized, reused.Code, reused.Body.String())
	cookies = reused.Result().Cookies()
	require.Len(t, cookies, 1)
	assert.Equal(t, "__Host-amplop-challenge", cookies[0].Name)
	assert.Negative(t, cookies[0].MaxAge)
	var attempts int
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_attempts WHERE user_id=$1", f.userID).Scan(&attempts))
	assert.Equal(t, 1, attempts, "success removes only its own reservation")
}

func TestCodeFailureLimit(t *testing.T) {
	f := newCodeFixture(t)
	challenge := startCodeSignIn(t, f)
	for i := 1; i <= 5; i++ {
		_, err := f.codes.Complete(t.Context(), challenge.Secret, sensitive.NewText("wrong"), session.Device{})
		if i == 5 {
			require.ErrorIs(t, err, session.ErrInvalidChallenge)
			continue
		}
		require.ErrorIs(t, err, totp.ErrInvalidCode)
	}
	var count int
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_challenges").Scan(&count))
	assert.Zero(t, count)
	newChallenge := startCodeSignIn(t, f)
	_, err := f.codes.Complete(t.Context(), newChallenge.Secret, sensitive.NewText(f.code), session.Device{})
	require.ErrorIs(t, err, totp.ErrThrottled, "a fresh challenge must not reset user limits")
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM sessions").Scan(&count))
	assert.Zero(t, count)
}

func TestCodeChallengeExpiry(t *testing.T) {
	f := newCodeFixture(t)
	challenge := startCodeSignIn(t, f)
	f.now = challenge.ExpiresAt

	issued, err := f.codes.Complete(t.Context(), challenge.Secret, sensitive.NewText(f.code), session.Device{})

	require.ErrorIs(t, err, session.ErrInvalidChallenge)
	assert.Empty(t, issued)
	var count int
	require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM sign_in_challenges").Scan(&count))
	assert.Zero(t, count)
}

func TestCodeSignInParallel(t *testing.T) {
	for _, kind := range []string{"totp", "backup"} {
		t.Run(kind, func(t *testing.T) {
			f := newCodeFixture(t)
			first, second := startCodeSignIn(t, f), startCodeSignIn(t, f)
			code := f.code
			if kind == "backup" {
				code = "abcde-fghjk"
			}
			start, results := make(chan struct{}), make(chan error, 2)
			for _, secret := range []string{first.Secret.Reveal(), second.Secret.Reveal()} {
				go func() {
					<-start
					_, err := f.codes.Complete(t.Context(), sensitive.NewText(secret), sensitive.NewText(code), session.Device{})
					results <- err
				}()
			}
			close(start)
			var accepted, rejected int
			for range 2 {
				err := postgrestest.Receive(t, results, "a sign-in did not finish")
				if errors.Is(err, totp.ErrInvalidCode) {
					rejected++
					continue
				}
				require.NoError(t, err)
				accepted++
			}
			assert.Equal(t, 1, accepted)
			assert.Equal(t, 1, rejected)
			var count int
			require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM sessions").Scan(&count))
			assert.Equal(t, 1, count)
			if kind == "backup" {
				require.NoError(t, f.conn.QueryRow(t.Context(), "SELECT count(*) FROM totp_backup_codes").Scan(&count))
				assert.Zero(t, count)
			}
		})
	}
}

func TestCodeSignInRollback(t *testing.T) {
	for _, kind := range []string{"totp", "backup"} {
		t.Run(kind, func(t *testing.T) {
			f := newCodeFixture(t)
			challenge := startCodeSignIn(t, f)
			_, err := f.conn.Exec(t.Context(), `CREATE FUNCTION reject_code_signin() RETURNS trigger LANGUAGE plpgsql AS
			$$ BEGIN RAISE EXCEPTION 'forced sign-in failure'; END $$;
			CREATE CONSTRAINT TRIGGER reject_code_signin AFTER INSERT ON sessions
			DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION reject_code_signin();`)
			require.NoError(t, err)
			code := f.code
			if kind == "backup" {
				code = "ABCDE-FGHJK"
			}

			issued, err := f.codes.Complete(t.Context(), challenge.Secret, sensitive.NewText(code), session.Device{})

			require.ErrorContains(t, err, "forced sign-in failure")
			assert.Empty(t, issued)
			var challenges, codes, sessions, attempts int
			var step int64
			require.NoError(t, f.conn.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM sign_in_challenges),
			(SELECT count(*) FROM totp_backup_codes), (SELECT count(*) FROM sessions),
			(SELECT count(*) FROM totp_attempts), (SELECT last_step FROM user_totp WHERE user_id=$1)`, f.userID).Scan(&challenges, &codes, &sessions, &attempts, &step))
			assert.Equal(t, 1, challenges)
			assert.Equal(t, 1, codes)
			assert.Zero(t, sessions)
			assert.Equal(t, 1, attempts)
			assert.Equal(t, int64(-1), step)
		})
	}
}

func TestPasswordEnrollmentRace(t *testing.T) {
	f := newCodeFixture(t)
	_, err := f.conn.Exec(t.Context(), "UPDATE user_totp SET confirmed_at=NULL WHERE user_id=$1", f.userID)
	require.NoError(t, err)
	tx, err := f.conn.Begin(t.Context())
	require.NoError(t, err)
	defer tx.Rollback(t.Context()) //nolint:errcheck // Only cleans up after a failed test; after Commit it reports the transaction closed.
	_, err = tx.Exec(t.Context(), "SELECT id FROM users WHERE id=$1 FOR UPDATE", f.userID)
	require.NoError(t, err)
	_, err = tx.Exec(t.Context(), "UPDATE user_totp SET confirmed_at=$1 WHERE user_id=$2", f.now, f.userID)
	require.NoError(t, err)
	var issued session.SignedIn
	done := postgrestest.Blocked(t, f.db.pool, func() (err error) {
		issued, err = f.sessions.StartSignIn(t.Context(), "alice@example.com", sensitive.NewText(codeSignInPassword), session.Device{Addr: netip.MustParseAddr("192.0.2.1")})
		return err
	})
	require.NoError(t, tx.Commit(t.Context()))
	require.NoError(t, <-done)
	assert.Equal(t, session.SignInStepTOTP, issued.Step, "read the confirmed factor after acquiring the owner lock")
}
