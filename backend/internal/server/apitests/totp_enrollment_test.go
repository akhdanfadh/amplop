package apitests

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// Finishing an enrollment turns two-factor authentication on: the backup
// codes that were shown work, every session of the account that the
// password alone had opened ends, and the browser goes on with a new one.
// An unfinished sign-in stays: it still needs a code of the authenticator.
// An administrator has administrator access from then on.
func TestTOTPEnrollmentFinish(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, email string
		// given returns a deployment whose account with email is signed in on
		// the client, without two-factor authentication.
		given func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client)
		// access is an operation the account may use afterwards.
		access string
	}{
		{"member", servertest.MemberEmail, func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			return deployment, deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime}), deployment.Member(t)
		}, "/api/v0/sessions"},
		{"first administrator", firstAdminEmail, adminWithoutTOTP, "/api/v0/members"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an account signed in from two browsers, one of which was
			// shown the backup codes, a failed and an unfinished sign-in, and
			// someone else's session.
			deployment, api, client := c.given(t)
			account := memberID(t, deployment, c.email)
			other, _ := signInAs(t, api, c.email, "")
			stranger := insertUser(t, deployment, "stranger@example.org", "member")
			saveExpiredSessions(t, deployment, stranger)
			saveSignInFailures(t, deployment, c.email, visitorClient, 1, deployment.Clock.Now())
			_, err := deployment.DB.Exec(t.Context(), "INSERT INTO sign_in_challenges (token_hash, user_id, expires_at) VALUES (sha256('unfinished'), $1, $2)",
				account, deployment.Clock.Now().Add(5*time.Minute))
			require.NoError(t, err)
			secret := startEnrollment(t, api, client, passwordOf(c.email))
			backupCodes, token := checkEnrollmentCode(t, deployment, api, client, secret)
			deployment.Clock.Advance(time.Minute)
			request := finishRequest(t, api, token)
			request.Header.Set("User-Agent", "the finishing browser")

			// When that browser says the codes are saved.
			got := answerOf(t, client, request)

			// Then two-factor is on, with the codes that were shown.
			require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
			assert.JSONEq(t, `{"data":{"status":"on","backupCodesLeft":`+strconv.Itoa(len(backupCodes))+`,"backupCodesWaiting":false}}`, string(got.body))
			assert.Zero(t, rowsOf(t, deployment, "totp_waiting_backup_codes", account))

			// And the account has the one new session, and no one else lost
			// theirs.
			assert.Equal(t, 1, rowsOf(t, deployment, "sessions", account))
			assert.Equal(t, expiredSessions, rowsOf(t, deployment, "sessions", stranger))
			assertSessionRefused(t, answerOf(t, other, currentRequest(t, api, http.MethodGet)))
			saved := newestSession(t, deployment, account)
			assert.Equal(t, deployment.Clock.Now(), saved.CreatedAt)
			cookie := assertSetsCookie(t, got.header, sessionCookieName, saved.ExpiresAt.Sub(deployment.Clock.Now()))
			assert.NotContains(t, string(got.body), cookie)
			assert.Equal(t, "the finishing browser", saved.UserAgent)
			assert.Equal(t, "127.0.0.1", saved.SignedInFrom)
			status, body := sendJSON(t, client, http.MethodGet, api.URL.JoinPath(c.access).String(), "")
			assert.Equal(t, http.StatusOK, status, "body: %s", body)

			// And guesses at the password still count, and the unfinished
			// sign-in stays.
			assert.Equal(t, 1, countRows(t, deployment, "sign_in_attempts"))
			assert.Equal(t, 1, rowsOf(t, deployment, "sign_in_challenges", account))

			// And a code that was shown signs in.
			again := servertest.NewClient(t)
			startCodeSignIn(t, api, again, c.email)
			status, body = sendRequest(t, again, codeRequest(t, api, backupCodes[0]))
			assert.Equal(t, http.StatusCreated, status, "body: %s", body)
		})
	}
}

// Only the browser that was shown the backup codes of a live enrollment can
// finish it, once. A refusal says why, saves nothing and keeps the
// session.
func TestTOTPEnrollmentFinishRefused(t *testing.T) {
	t.Parallel()
	const (
		notWaitingType        = "/api/v0/problems/backup-codes-not-waiting"
		notPendingType        = "/api/v0/problems/totp-not-pending"
		alreadyOnType         = "/api/v0/problems/totp-already-on"
		enrollmentExpiredType = "/api/v0/problems/totp-enrollment-expired"
	)
	// checked returns the token of an enrollment whose code was checked.
	checked := func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
		_, token := checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, servertest.MemberPassword))
		return token
	}
	// 32 bytes, as a real token is.
	otherToken := base64.RawURLEncoding.EncodeToString(make([]byte, 32))

	for _, c := range []struct {
		name string
		// given brings the member's enrollment to c's state and returns the
		// token to send.
		given   func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string
		problem string
	}{
		{"another token", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			checked(t, deployment, api, client)
			return otherToken
		}, notWaitingType},
		{"a malformed token", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			checked(t, deployment, api, client)
			return "malformed"
		}, notWaitingType},
		{"no enrollment", func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) string { return otherToken }, notPendingType},
		{"a code not checked yet", func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			startEnrollment(t, api, client, servertest.MemberPassword)
			return otherToken
		}, notWaitingType},
		{"finished before", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			token := checked(t, deployment, api, client)
			status, body := sendRequest(t, client, finishRequest(t, api, token))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			return token
		}, alreadyOnType},
		// An enrollment lasts 15 minutes (startTOTPEnrollment's
		// description).
		{"too late", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			token := checked(t, deployment, api, client)
			deployment.Clock.Advance(15 * time.Minute)
			return token
		}, enrollmentExpiredType},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a signed-in member whose enrollment is c.name.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client := deployment.Member(t)
			member := memberID(t, deployment, servertest.MemberEmail)
			token := c.given(t, deployment, api, client)
			before, waiting := accountRows(t, deployment.DB, member), rowsOf(t, deployment, "totp_waiting_backup_codes", member)

			// When they finish it.
			got := answerOf(t, client, finishRequest(t, api, token))

			// Then the answer says why not, and nothing changed.
			require.Equal(t, http.StatusConflict, got.status, "body: %s", got.body)
			typ, _ := problemOf(t, got.body)
			assert.Equal(t, c.problem, typ)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
			assert.Equal(t, waiting, rowsOf(t, deployment, "totp_waiting_backup_codes", member))
			status, body := sendRequest(t, client, currentRequest(t, api, http.MethodGet))
			assert.Equal(t, http.StatusOK, status, "body: %s", body)
		})
	}
}

// A finish that fails at its last write, or only at its commit, changes
// nothing: the same browser can finish with the same token later.
func TestTOTPEnrollmentFinishRollsBack(t *testing.T) {
	t.Parallel()
	const refuse = `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`
	// The last write saves the new session.
	for name, trigger := range map[string]string{
		"last write refused": "CREATE TRIGGER refuse_write BEFORE INSERT ON sessions FOR EACH ROW EXECUTE FUNCTION refuse_write()",
		"commit refused":     "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON sessions DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a member shown their backup codes, and a database that
			// refuses the finish's end.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client := deployment.Member(t)
			member := memberID(t, deployment, servertest.MemberEmail)
			_, token := checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, servertest.MemberPassword))
			before := accountRows(t, deployment.DB, member)
			_, err := deployment.DB.Exec(t.Context(), refuse+trigger)
			require.NoError(t, err)

			// When they finish.
			got := answerOf(t, client, servertest.ExpectStatus(finishRequest(t, api, token), http.StatusInternalServerError))

			// Then nothing changed, and the finish works once the database
			// lets it.
			require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
			assert.NotContains(t, string(got.body), "write refused")
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
			_, err = deployment.DB.Exec(t.Context(), "DROP TRIGGER refuse_write ON sessions")
			require.NoError(t, err)
			status, body := sendRequest(t, client, finishRequest(t, api, token))
			assert.Equal(t, http.StatusOK, status, "body: %s", body)
		})
	}
}

// A finish waits for a change that holds the member's row. One that ended
// the session meanwhile, or deactivated the member, leaves nothing to
// finish: a new session would undo it.
func TestTOTPEnrollmentFinishWaitsForMember(t *testing.T) {
	t.Parallel()
	for name, change := range map[string]string{
		"deactivated":   "UPDATE users SET deactivated_at = created_at WHERE id = $1",
		"session ended": "DELETE FROM sessions WHERE user_id = $1",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a member shown their backup codes, whose row another
			// transaction holds.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client := deployment.Member(t)
			member := memberID(t, deployment, servertest.MemberEmail)
			_, token := checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, servertest.MemberPassword))
			holder := takeLocks(t, deployment, lockAccount, member)

			// When they finish, and the holder changes the account meanwhile.
			var got awayAnswer
			finished := postgrestest.Blocked(t, deployment.DB, sendInto(&got, client, finishRequest(t, api, token)),
				"the finish did not wait for the member's row")
			_, err := holder.Exec(t.Context(), change, member)
			require.NoError(t, err)
			changed := accountRows(t, holder, member)
			require.NoError(t, holder.Commit(t.Context()))
			require.NoError(t, postgrestest.Receive(t, finished, "the finish did not end"))

			// Then the browser is signed out, and the account is as the holder
			// left it.
			assertSessionRefused(t, got)
			assert.Equal(t, changed, accountRows(t, deployment.DB, member))
		})
	}
}

// Starting an enrollment asks for the password, under the sign-in limits:
// a session cookie alone cannot be used to guess it.
func TestTOTPEnrollmentStartPassword(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, password string
		// failures is how many sign-ins failed before for the member's email
		// from this client.
		failures int
		status   int
		problem  string
		field    string
		// counted is whether the request adds a failure.
		counted int
	}{
		{"right", servertest.MemberPassword, 0, http.StatusCreated, "", "", 0},
		{"wrong", "a wrong password", 0, http.StatusUnprocessableEntity, "/api/v0/problems/invalid-password", "body.password", 1},
		{"right, after too many failures", servertest.MemberPassword, pairFailures, http.StatusTooManyRequests, signInThrottledType, "", 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a signed-in member with c's failed sign-ins.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			saveSignInFailures(t, deployment, servertest.MemberEmail, visitorClient, c.failures, deployment.Clock.Now())

			// When they start an enrollment with c's password.
			body, err := json.Marshal(map[string]string{"password": c.password})
			require.NoError(t, err)
			got := answerOf(t, deployment.Member(t), jsonRequest(t, http.MethodPost, api.URL.JoinPath("/api/v0/totp").String(), string(body)))

			// Then the password decides, and a wrong one counts as a failed
			// sign-in for that email from that client.
			require.Equal(t, c.status, got.status, "body: %s", got.body)
			var failures int
			require.NoError(t, deployment.DB.QueryRow(t.Context(),
				"SELECT count(*) FROM sign_in_attempts WHERE email = $1 AND client_prefix = $2", servertest.MemberEmail, visitorClient).Scan(&failures))
			assert.Equal(t, c.failures+c.counted, failures)
			if c.problem == "" {
				return
			}
			typ, field := problemOf(t, got.body)
			assert.Equal(t, c.problem, typ)
			assert.Equal(t, c.field, field)
			if c.status == http.StatusTooManyRequests {
				assert.Positive(t, retryAfter(t, got.header))
			}
		})
	}
}

// finishRequest returns a request to api to finish an enrollment with
// token.
func finishRequest(t *testing.T, api *servertest.Copy, token string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath("/api/v0/totp/enrollment/finish").String(), `{"token":"`+token+`"}`)
}
