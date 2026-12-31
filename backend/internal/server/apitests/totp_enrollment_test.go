package apitests

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"slices"
	"strings"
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
func TestTOTPEnrollmentFinish(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, email string
		// given returns a deployment whose account with email is signed in on
		// the client, without two-factor authentication.
		given func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client)
	}{
		{"member", servertest.MemberEmail, func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			return deployment, deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime}), deployment.Member(t)
		}},
		{"first administrator", firstAdminEmail, adminWithoutTOTP},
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
			_, err := deployment.DB.Exec(t.Context(), "INSERT INTO transient.sign_in_challenges (token_hash, user_id, expires_at) VALUES (sha256('unfinished'), $1, $2)",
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
			assert.JSONEq(t, totpStatusBody("on", len(backupCodes), false), string(got.body))
			assert.Zero(t, rowsOf(t, deployment, "transient.totp_waiting_backup_codes", account))

			// And the account has the one new session, and no one else lost
			// theirs.
			assert.Equal(t, 1, rowsOf(t, deployment, "transient.sessions", account))
			assert.Equal(t, expiredSessions, rowsOf(t, deployment, "transient.sessions", stranger))
			assertSessionRefused(t, answerOf(t, other, currentRequest(t, api, http.MethodGet)))
			saved := newestSession(t, deployment, account)
			assert.Equal(t, deployment.Clock.Now(), saved.CreatedAt)
			cookie := assertSetsCookie(t, got.header, sessionCookieName, saved.ExpiresAt.Sub(deployment.Clock.Now()))
			assert.NotContains(t, string(got.body), cookie)
			assert.Equal(t, "the finishing browser", saved.UserAgent)
			assert.Equal(t, "127.0.0.1", saved.SignedInFrom)
			status, body := sendJSON(t, client, http.MethodGet, api.URL.JoinPath("/api/v0/sessions").String(), "")
			assert.Equal(t, http.StatusOK, status, "body: %s", body)

			// And guesses at the password still count, and the unfinished
			// sign-in stays.
			assert.Equal(t, 1, countAttempts(t, deployment, signInAttempts))
			assert.Equal(t, 1, rowsOf(t, deployment, "transient.sign_in_challenges", account))

			// And the log holds nothing that was sent or shown.
			assertNotLogged(t, api, append([]string{token, secret, cookie}, backupCodes...)...)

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
		{"too late", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			token := checked(t, deployment, api, client)
			deployment.Clock.Advance(enrollmentLifetime)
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
			before := accountRows(t, deployment.DB, member)

			// When they finish it.
			got := answerOf(t, client, finishRequest(t, api, token))

			// Then the answer says why not, and nothing changed.
			require.Equal(t, http.StatusConflict, got.status, "body: %s", got.body)
			typ, _ := problemOf(t, got.body)
			assert.Equal(t, c.problem, typ)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
			status, body := sendRequest(t, client, currentRequest(t, api, http.MethodGet))
			assert.Equal(t, http.StatusOK, status, "body: %s", body)
		})
	}
}

// A finish that fails at its last write, or only at its commit, changes
// nothing: the same browser can finish with the same token later.
func TestTOTPEnrollmentFinishRollsBack(t *testing.T) {
	t.Parallel()
	// The last write saves the new session.
	for name, trigger := range map[string]string{
		"last write refused": "CREATE TRIGGER refuse_write BEFORE INSERT ON transient.sessions FOR EACH ROW EXECUTE FUNCTION refuse_write()",
		"commit refused":     "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON transient.sessions DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()",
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
			_, err := deployment.DB.Exec(t.Context(), refuseWrites+trigger)
			require.NoError(t, err)

			// When they finish.
			got := answerOf(t, client, servertest.ExpectStatus(finishRequest(t, api, token), http.StatusInternalServerError))

			// Then nothing changed, and the finish works once the database
			// lets it.
			require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
			assert.NotContains(t, string(got.body), "write refused")
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
			_, err = deployment.DB.Exec(t.Context(), "DROP TRIGGER refuse_write ON transient.sessions")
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
		"deactivated":   deactivateMember,
		"session ended": "DELETE FROM transient.sessions WHERE user_id = $1",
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

// Starting an enrollment and showing its backup codes again each ask for the
// password, under the sign-in limits: a session cookie alone cannot be used
// to guess it. A refused one makes and shows no secret and no codes.
func TestTOTPEnrollmentPassword(t *testing.T) {
	t.Parallel()
	const missing = `{"type":"/api/v0/problems/validation-error","status":422,"title":"Invalid request","detail":"Correct the rejected request inputs.",
		"errors":[{"location":"body.currentPassword","message":"This field is required."}]}`
	const throttled = `{"type":"/api/v0/problems/sign-in-throttled","status":429,"title":"Too many attempts","detail":"Too many failed attempts."}`
	for _, operation := range []struct {
		name, path string
		// status is the answer to the right password.
		status int
		given  func(t *testing.T, m totpMember)
	}{
		{"start", totpPath, http.StatusCreated, func(*testing.T, totpMember) {}},
		{"show the codes again", waitingCodesPath, http.StatusOK, func(t *testing.T, m totpMember) {
			checkEnrollmentCode(t, m.deployment, m.api, m.client, startEnrollment(t, m.api, m.client, servertest.MemberPassword))
		}},
	} {
		for _, c := range []struct {
			name, body string
			// failures is how many sign-ins failed before for the member's
			// email from this client.
			failures int
			// problem is the refusal, or empty where the password is accepted.
			problem string
			// counted is how many failures the request adds.
			counted int
		}{
			{"right", `{"currentPassword":"` + servertest.MemberPassword + `"}`, 0, "", 0},
			{"missing", `{}`, 0, missing, 0},
			{"empty", `{"currentPassword":""}`, 0, wrongPasswordProblem, 0},
			{"wrong", `{"currentPassword":"a wrong password"}`, 0, wrongPasswordProblem, 1},
			{"the last wrong one the limit allows", `{"currentPassword":"a wrong password"}`, pairFailures - 1, wrongPasswordProblem, 1},
			{"wrong, after too many failures", `{"currentPassword":"a wrong password"}`, pairFailures, throttled, 0},
			{"right, after too many failures", `{"currentPassword":"` + servertest.MemberPassword + `"}`, pairFailures, throttled, 0},
			{"empty, after too many failures", `{"currentPassword":""}`, pairFailures, wrongPasswordProblem, 0},
		} {
			t.Run(operation.name+"/"+c.name, func(t *testing.T) {
				t.Parallel()
				// Given a signed-in member with c's failed sign-ins, whose
				// setup is where the operation needs it.
				m := newMember(t)
				operation.given(t, m)
				saveSignInFailures(t, m.deployment, servertest.MemberEmail, visitorClient, c.failures, m.deployment.Clock.Now())
				before := accountRows(t, m.deployment.DB, m.id)

				// When they send c's body.
				got := answerOf(t, m.client, jsonRequest(t, http.MethodPost, m.api.URL.JoinPath(operation.path).String(), c.body))

				// Then a wrong password the limit lets through counts as a
				// failed sign-in for that email from that client, and nothing
				// else does.
				want := slices.Repeat([]signInFailure{{servertest.MemberEmail, visitorClient}}, c.failures+c.counted)
				assert.Equal(t, want, signInFailures(t, m.deployment))
				if c.problem == "" {
					assert.Equal(t, operation.status, got.status, "body: %s", got.body)
					return
				}
				// And a refusal says only why, and changed nothing.
				assertProblem(t, c.problem, got)
				assertOnlyCounted(t, m.deployment, m.id, before, signInAttempts, c.counted)
				if got.status == http.StatusTooManyRequests {
					assert.Positive(t, retryAfter(t, got.header))
				}
			})
		}
	}
}

// A start shows an authenticator's secret and saves it sealed. Within the
// enrollment's lifetime, starting again in the same session shows the same
// one, so a reload loses nothing. After it, or in another session, the old
// secret and the codes that waited for it are gone for good.
func TestTOTPEnrollmentStart(t *testing.T) {
	t.Parallel()
	type started struct{ Secret, URI string }
	// start starts an enrollment as client and returns what the answer shows.
	start := func(t *testing.T, api *servertest.Copy, client *http.Client) started {
		got := answerOf(t, client, totpRequest(t, api, totpPath, "currentPassword", servertest.MemberPassword))
		require.Equal(t, http.StatusCreated, got.status, "body: %s", got.body)
		assert.Empty(t, got.header.Values("Set-Cookie"))
		var shown struct{ Data started }
		require.NoError(t, json.Unmarshal(got.body, &shown))
		require.NotEmpty(t, shown.Data.Secret)
		assert.Contains(t, shown.Data.URI, "secret="+shown.Data.Secret)
		return shown.Data
	}

	t.Run("the first", func(t *testing.T) {
		t.Parallel()
		// Given a member who never set two-factor up.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)

		// When they start.
		shown := start(t, api, client)

		// Then the secret is saved sealed, and nothing is on yet.
		var ciphertext []byte
		var confirmed bool
		var startedAt time.Time
		require.NoError(t, deployment.DB.QueryRow(t.Context(),
			"SELECT secret_ciphertext, confirmed_at IS NOT NULL, started_at FROM user_totp WHERE user_id = $1", member).Scan(&ciphertext, &confirmed, &startedAt))
		assert.NotContains(t, string(ciphertext), shown.Secret)
		assert.False(t, confirmed)
		assert.Equal(t, deployment.Clock.Now(), startedAt.UTC())
		assert.Equal(t, int64(-1), savedStep(t, deployment, member), "no code was accepted yet")
		assertNotLogged(t, api, servertest.MemberPassword, shown.Secret, shown.URI)
	})

	t.Run("again in time", func(t *testing.T) {
		t.Parallel()
		// Given an enrollment about to run out of time, and a wrong code sent
		// for it.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
		first := start(t, api, client)
		saveCodeFailures(t, deployment, member, 1, deployment.Clock.Now())
		before := accountRows(t, deployment.DB, member)
		deployment.Clock.Advance(enrollmentLifetime - time.Second)

		// When the member starts again.
		second := start(t, api, client)

		// Then they see the same authenticator, its time does not start
		// again, and the wrong code still counts.
		assert.Equal(t, first, second)
		assert.Equal(t, before, accountRows(t, deployment.DB, member))
	})

	t.Run("after its time", func(t *testing.T) {
		t.Parallel()
		// Given an enrollment that ran out of time while its backup codes
		// waited to be saved, and a wrong code.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
		client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
		first := start(t, api, client)
		checkEnrollmentCode(t, deployment, api, client, first.Secret)
		deployment.Clock.Advance(enrollmentLifetime)
		saveCodeFailures(t, deployment, member, 1, deployment.Clock.Now())

		// When the member starts again.
		second := start(t, api, client)

		// Then it is a new authenticator, whose code is not checked yet, and
		// the wrong code no longer counts.
		assert.NotEqual(t, first.Secret, second.Secret)
		assert.Zero(t, accountAttempts(t, deployment, codeAttempts, member))
		assert.Zero(t, rowsOf(t, deployment, "transient.totp_waiting_backup_codes", member))
		assertTOTPStatus(t, api, client, totpStatusBody("pending", 0, false))
		checkEnrollmentCode(t, deployment, api, client, second.Secret)
	})

	t.Run("in another browser", func(t *testing.T) {
		t.Parallel()
		// Given a member whose backup codes wait to be saved in one browser,
		// who is signed in to a second and has sent as many wrong codes as
		// they may.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
		client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
		other, _ := signInAs(t, api, servertest.MemberEmail, "")
		first := start(t, api, client)
		checkEnrollmentCode(t, deployment, api, client, first.Secret)
		deployment.Clock.Advance(time.Minute)
		saveCodeFailures(t, deployment, member, codeFailures, deployment.Clock.Now())

		// When they start in the second.
		second := start(t, api, other)

		// Then it is an enrollment of its own, with all of its time and no
		// codes waiting, and the second browser goes on with it at once.
		assert.NotEqual(t, first.Secret, second.Secret)
		assert.Zero(t, rowsOf(t, deployment, "transient.totp_waiting_backup_codes", member))
		var startedAt time.Time
		require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT started_at FROM user_totp WHERE user_id = $1", member).Scan(&startedAt))
		assert.Equal(t, deployment.Clock.Now(), startedAt.UTC())
		checkEnrollmentCode(t, deployment, api, other, second.Secret)
	})
}

// A start is refused once the enrollment's code was checked, whose backup
// codes would be lost, and with two-factor on. A password longer than the
// contract takes is refused as input, and checked by no one.
func TestTOTPEnrollmentStartRefused(t *testing.T) {
	t.Parallel()
	// The most characters the contract takes: account's PasswordMaxLength.
	const longest = 128
	nothing := func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) {}
	for _, c := range []struct {
		name     string
		given    func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client)
		password string
		problem  string
		// counted is how many failed sign-ins the request counts.
		counted int
	}{
		{"code checked", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, servertest.MemberPassword))
		}, servertest.MemberPassword, codeCheckedProblem, 0},
		{"on", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			enrollTOTP(t, deployment, api, client, servertest.MemberPassword)
		}, servertest.MemberPassword, alreadyOnProblem, 0},
		{"the longest password is checked", nothing, strings.Repeat("p", longest), wrongPasswordProblem, 1},
		{"a longer one is refused as input", nothing, strings.Repeat("p", longest+1), `{"type":"/api/v0/problems/validation-error","status":422,"title":"Invalid request","detail":"Correct the rejected request inputs.",
			"errors":[{"location":"body.currentPassword","message":"Use at most 128 characters."}]}`, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member whose two-factor is in c's state, and a wrong
			// code they sent.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
			c.given(t, deployment, api, client)
			saveCodeFailures(t, deployment, member, 1, deployment.Clock.Now())
			before := accountRows(t, deployment.DB, member)

			// When they start an enrollment with c's password.
			got := answerOf(t, client, totpRequest(t, api, totpPath, "currentPassword", c.password))

			// Then the answer says why not, and nothing changed.
			assertProblem(t, c.problem, got)
			assertOnlyCounted(t, deployment, member, before, signInAttempts, c.counted)
		})
	}
}

// A right code proves the authenticator and shows the backup codes, once
// they are saved. Two-factor stays off until the member says they have
// them.
func TestTOTPEnrollmentCode(t *testing.T) {
	t.Parallel()
	// Given a member who started a minute ago and sent two wrong codes, and
	// an administrator who sent as many as they may.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
	client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
	startedAt := deployment.Clock.Now()
	secret := startEnrollment(t, api, client, servertest.MemberPassword)
	saveCodeFailures(t, deployment, member, 2, startedAt)
	deployment.Clock.Advance(time.Minute)
	admin := adminID(t, deployment)
	saveCodeFailures(t, deployment, admin, codeFailures, deployment.Clock.Now())
	adminBefore := accountRows(t, deployment.DB, admin)
	code := deployment.AuthenticatorCode(t, secret)

	// When the member sends the authenticator's code.
	got := answerOf(t, client, totpRequest(t, api, enrollmentCodePath, "code", code))

	// Then the codes it shows wait, for as long as the enrollment has left,
	// hashed and sealed.
	shown := shownCodesOf(t, got)
	var hashes []string
	var sealed []byte
	var expiresAt time.Time
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT code_hashes, codes_ciphertext, expires_at FROM transient.totp_waiting_backup_codes WHERE user_id = $1", member).Scan(&hashes, &sealed, &expiresAt))
	assert.Len(t, hashes, len(shown.BackupCodes))
	assert.NotEmpty(t, sealed)
	assert.NotContains(t, string(sealed), shown.BackupCodes[0])
	assert.Equal(t, startedAt.Add(enrollmentLifetime), expiresAt.UTC())
	assert.Zero(t, rowsOf(t, deployment, "totp_backup_codes", member), "no code is active yet")

	// And the code cannot be used again, and only the wrong ones count, each
	// for whoever sent it.
	assert.Equal(t, codeStep(deployment.Clock.Now()), savedStep(t, deployment, member))
	assert.Equal(t, 2, codeAttemptsAt(t, deployment, member, startedAt))
	assert.Equal(t, 2, accountAttempts(t, deployment, codeAttempts, member))
	assert.Equal(t, adminBefore, accountRows(t, deployment.DB, admin))

	// And two-factor is not on yet, so a sign-in needs no code.
	assertTOTPStatus(t, api, client, totpStatusBody("pending", 0, true))
	signInAs(t, api, servertest.MemberEmail, "")
	assertNotLogged(t, api, append(shown.BackupCodes, code, shown.Token, secret)...)
}

// A code is refused, and shows nothing, when no enrollment waits for one or
// when it is wrong. Only a wrong code counts toward the limit.
func TestTOTPEnrollmentCodeRefused(t *testing.T) {
	t.Parallel()
	const invalidCodeProblem = `{"type":"/api/v0/problems/invalid-totp-code","status":422,"title":"Invalid authenticator code","detail":"Enter the current code from the authenticator entry you just added.",
		"errors":[{"location":"body.code","message":"Enter the current code from the authenticator entry you just added."}]}`
	// right returns a given that brings the enrollment to a state with then,
	// and sends a code the authenticator shows.
	right := func(then func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client, secret string)) func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) string {
		return func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			secret := startEnrollment(t, api, client, servertest.MemberPassword)
			then(t, deployment, api, client, secret)
			return deployment.AuthenticatorCode(t, secret)
		}
	}
	for _, c := range []struct {
		name string
		// given brings the member's two-factor to c's state and returns the
		// code to send.
		given   func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string
		problem string
		// counted is how many wrong codes the request counts.
		counted int
	}{
		{"nothing started", func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) string { return "123456" }, notPendingProblem, 0},
		{"too late", right(func(_ *testing.T, deployment *servertest.Deployment, _ *servertest.Copy, _ *http.Client, _ string) {
			deployment.Clock.Advance(enrollmentLifetime)
		}), enrollmentExpiredProblem, 0},
		{"checked before", right(func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client, secret string) {
			checkEnrollmentCode(t, deployment, api, client, secret)
			deployment.Clock.Advance(time.Minute)
		}), codeCheckedProblem, 0},
		{"on", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			secret, _ := enrollTOTP(t, deployment, api, client, servertest.MemberPassword)
			deployment.Clock.Advance(time.Minute)
			return deployment.AuthenticatorCode(t, secret)
		}, alreadyOnProblem, 0},
		{"a wrong code", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			return wrongCode(t, deployment, startEnrollment(t, api, client, servertest.MemberPassword))
		}, invalidCodeProblem, 1},
		{"six characters that are no digits", func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			startEnrollment(t, api, client, servertest.MemberPassword)
			return "12345x"
		}, invalidCodeProblem, 1},
		{"a longer code is refused as input", func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			startEnrollment(t, api, client, servertest.MemberPassword)
			return "1234567"
		}, longCodeProblem, 0},
		// Every code of the first browser's authenticator is wrong for the
		// second's, and none may count as a guess.
		{"started again in another browser", right(func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, _ *http.Client, _ string) {
			other, _ := signInAs(t, api, servertest.MemberEmail, "")
			startEnrollment(t, api, other, servertest.MemberPassword)
		}), notPendingProblem, 0},
		{"a secret that cannot be read", right(func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy, _ *http.Client, _ string) {
			_, err := deployment.DB.Exec(t.Context(), damageSecrets)
			require.NoError(t, err)
		}), unexpectedProblem, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member whose enrollment is in c's state.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
			code := c.given(t, deployment, api, client)
			before := accountRows(t, deployment.DB, member)

			// When they send c's code.
			request := totpRequest(t, api, enrollmentCodePath, "code", code)
			if c.problem == unexpectedProblem {
				request = servertest.ExpectStatus(request, http.StatusInternalServerError)
			}
			got := answerOf(t, client, request)

			// Then the answer says why not, and nothing changed but the count.
			assertProblem(t, c.problem, got)
			assertOnlyCounted(t, deployment, member, before, codeAttempts, c.counted)
		})
	}
}

// A member can see an unfinished enrollment's backup codes again with their
// password, e.g. after a reload, with a new token. Only the newest token
// finishes.
func TestTOTPEnrollmentShowWaiting(t *testing.T) {
	t.Parallel()
	// Given a first administrator who was shown the backup codes.
	deployment, api, client := adminWithoutTOTP(t)
	backupCodes, token := checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, firstAdminPassword))

	// When they ask for them again.
	shown := shownCodesOf(t, answerOf(t, client, totpRequest(t, api, waitingCodesPath, "currentPassword", firstAdminPassword)))

	// Then the codes are the same, and only the token that came with them now
	// finishes.
	assert.Equal(t, backupCodes, shown.BackupCodes)
	assertNotLogged(t, api, append(backupCodes, firstAdminPassword, token, shown.Token)...)
	assertProblem(t, notWaitingProblem, answerOf(t, client, finishRequest(t, api, token)))
	status, body := sendRequest(t, client, finishRequest(t, api, shown.Token))
	assert.Equal(t, http.StatusOK, status, "body: %s", body)
}

// The answer that shows an enrollment's backup codes, the first time and
// again, says until when this session can finish with them: until the
// enrollment ends, or the session does, when that comes first.
func TestTOTPEnrollmentCodesExpiry(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name string
		// again says that the codes were shown once before.
		again bool
		// session is how long the session still lives as the enrollment starts,
		// and want how long the codes do.
		session, want time.Duration
	}{
		{"end with the enrollment", false, enrollmentLifetime + time.Minute, enrollmentLifetime},
		{"shown again end with the enrollment", true, enrollmentLifetime + time.Minute, enrollmentLifetime},
		{"end with a session that ends first", false, enrollmentLifetime - time.Minute, enrollmentLifetime - time.Minute},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member who started an enrollment on a session that ends
			// c.session later, and, for codes shown again, saw them a minute ago.
			m := newMember(t)
			startedAt := m.deployment.Clock.Now()
			_, err := m.deployment.DB.Exec(t.Context(), "UPDATE transient.sessions SET expires_at = $1 WHERE user_id = $2", startedAt.Add(c.session), m.id)
			require.NoError(t, err)
			m.secret = startEnrollment(t, m.api, m.client, servertest.MemberPassword)
			m.deployment.Clock.Advance(time.Minute)
			request := totpRequest(t, m.api, enrollmentCodePath, "code", m.code(t))
			if c.again {
				shownCodesOf(t, answerOf(t, m.client, request))
				m.deployment.Clock.Advance(time.Minute)
				request = totpRequest(t, m.api, waitingCodesPath, "currentPassword", servertest.MemberPassword)
			}

			// When it is shown the codes.
			shown := shownCodesOf(t, answerOf(t, m.client, request))

			// Then the answer gives that end.
			assert.Equal(t, startedAt.Add(c.want), shown.ExpiresAt)
		})
	}
}

// No backup codes are shown to another session than the one that started the
// enrollment, nor once none wait, and the token in use stays good.
func TestTOTPEnrollmentShowWaitingRefused(t *testing.T) {
	t.Parallel()
	check := func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
		checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, servertest.MemberPassword))
	}
	for _, c := range []struct {
		name    string
		given   func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client)
		problem string
	}{
		{"nothing started", func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) {}, notWaitingProblem},
		{"a code not checked yet", func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			startEnrollment(t, api, client, servertest.MemberPassword)
		}, notWaitingProblem},
		{"waiting in another browser", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, _ *http.Client) {
			other, _ := signInAs(t, api, servertest.MemberEmail, "")
			check(t, deployment, api, other)
		}, notWaitingProblem},
		{"too late", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			check(t, deployment, api, client)
			deployment.Clock.Advance(enrollmentLifetime)
		}, enrollmentExpiredProblem},
		{"on", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) {
			enrollTOTP(t, deployment, api, client, servertest.MemberPassword)
		}, alreadyOnProblem},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member whose two-factor is in c's state.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
			c.given(t, deployment, api, client)
			before := accountRows(t, deployment.DB, member)

			// When they ask for the codes that wait.
			got := answerOf(t, client, totpRequest(t, api, waitingCodesPath, "currentPassword", servertest.MemberPassword))

			// Then the answer says why not, and nothing changed.
			assertProblem(t, c.problem, got)
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
		})
	}
}

// Canceling removes an unfinished enrollment, whichever session started it,
// and the codes that wait for it, and leaves the sessions and the count of
// wrong codes. It turns no one's two-factor off.
func TestTOTPEnrollmentCancel(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, email string
		account     func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client)
	}{
		{"member", servertest.MemberEmail, func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
			deployment := servertest.NewDeployment(t, servertest.Options{})
			return deployment, deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime}), deployment.Member(t)
		}},
		{"first administrator", firstAdminEmail, adminWithoutTOTP},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an account whose backup codes wait, and which sent a wrong
			// code.
			deployment, api, client := c.account(t)
			account := memberID(t, deployment, c.email)
			want := accountRows(t, deployment.DB, account)
			checkEnrollmentCode(t, deployment, api, client, startEnrollment(t, api, client, passwordOf(c.email)))
			saveCodeFailures(t, deployment, account, 1, deployment.Clock.Now())

			// When it cancels.
			got := answerOf(t, client, cancelRequest(t, api))

			// Then the account is as it was before the enrollment, the wrong
			// code aside, and canceling again answers the same.
			require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
			assert.JSONEq(t, totpStatusBody("off", 0, false), string(got.body))
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assertOnlyCounted(t, deployment, account, want, codeAttempts, 1)
			status, body := sendRequest(t, client, cancelRequest(t, api))
			assert.Equal(t, http.StatusOK, status, "body: %s", body)
			assert.JSONEq(t, totpStatusBody("off", 0, false), string(body))
		})
	}

	t.Run("after stopping the offer", func(t *testing.T) {
		t.Parallel()
		// Given a member who stopped the offer, and then started an enrollment.
		m := newMember(t)
		stopOffer(t, m.api, m.client)
		startEnrollment(t, m.api, m.client, servertest.MemberPassword)

		// When they cancel it.
		got := answerOf(t, m.client, cancelRequest(t, m.api))

		// Then the offer stays stopped.
		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.JSONEq(t, stoppedStatusBody("off", 0, false), string(got.body))
	})

	t.Run("started in another browser", func(t *testing.T) {
		t.Parallel()
		// Given a member who started an enrollment in one browser, and is
		// signed in to a second.
		m := newMember(t)
		other, _ := signInAs(t, m.api, servertest.MemberEmail, "")
		startEnrollment(t, m.api, m.client, servertest.MemberPassword)

		// When they cancel in the second.
		status, body := sendRequest(t, other, cancelRequest(t, m.api))

		// Then nothing of it is left.
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.Zero(t, rowsOf(t, m.deployment, "user_totp", m.id))
	})

	t.Run("commit refused", func(t *testing.T) {
		t.Parallel()
		// Given a member whose backup codes wait, and a database that refuses
		// the commit of a cancel.
		m := newMember(t)
		checkEnrollmentCode(t, m.deployment, m.api, m.client, startEnrollment(t, m.api, m.client, servertest.MemberPassword))
		before := accountRows(t, m.deployment.DB, m.id)
		_, err := m.deployment.DB.Exec(t.Context(), refuseWrites+refuseFactorCommit)
		require.NoError(t, err)

		// When they cancel.
		got := answerOf(t, m.client, servertest.ExpectStatus(cancelRequest(t, m.api), http.StatusInternalServerError))

		// Then the answer does not say it is off, and nothing changed.
		assertProblem(t, unexpectedProblem, got)
		assert.Equal(t, before, accountRows(t, m.deployment.DB, m.id))
	})

	t.Run("on", func(t *testing.T) {
		t.Parallel()
		// Given an administrator with two-factor on.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		admin := adminID(t, deployment)
		before := accountRows(t, deployment.DB, admin)

		// When they cancel.
		got := answerOf(t, deployment.Admin(t), cancelRequest(t, api))

		// Then it stays on.
		assertProblem(t, alreadyOnProblem, got)
		assert.Equal(t, before, accountRows(t, deployment.DB, admin))
	})
}

// Every write to an enrollment waits for a change that holds the member's
// row. One that deactivated the member leaves nothing to write to, and a
// code that was not checked counts no guess.
func TestTOTPEnrollmentWaitsForMember(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		request func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, secret string) *http.Request
	}{
		{"start", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, _ string) *http.Request {
			// The enrollment under way is over, so the start has one to save.
			deployment.Clock.Advance(enrollmentLifetime)
			return totpRequest(t, api, totpPath, "currentPassword", servertest.MemberPassword)
		}},
		{"cancel", func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, _ string) *http.Request {
			return cancelRequest(t, api)
		}},
		{"code check", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, secret string) *http.Request {
			return totpRequest(t, api, enrollmentCodePath, "code", deployment.AuthenticatorCode(t, secret))
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member who started an enrollment, and whose row another
			// transaction holds.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
			request := c.request(t, deployment, api, startEnrollment(t, api, client, servertest.MemberPassword))
			holder := takeLocks(t, deployment, lockAccount, member)

			// When the member sends c's request, and the holder deactivates
			// them meanwhile.
			var got awayAnswer
			sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, client, request), "the request did not wait for the member's row")
			_, err := holder.Exec(t.Context(), deactivateMember, member)
			require.NoError(t, err)
			changed := accountRows(t, holder, member)
			require.NoError(t, holder.Commit(t.Context()))
			require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

			// Then the browser is signed out, and the account is as the holder
			// left it.
			assertSessionRefused(t, got)
			assert.Equal(t, changed, accountRows(t, deployment.DB, member))
		})
	}
}

// A code check that fails at its last write, or only at its commit, shows
// no codes and saves nothing, and the right code counts no guess.
func TestTOTPEnrollmentRollsBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, trigger string
		// counts is whether the count of this request's code shows anything:
		// a trigger that refuses to delete the attempt keeps it whatever
		// amplop does.
		counts bool
	}{
		// The last write deletes the accepted code's attempt.
		{"last write refused", codeAttempts.refuseDelete(), false},
		// The commit is refused on another table, which giving back an
		// attempt afterwards does not write.
		{"commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON transient.totp_waiting_backup_codes DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member who started an enrollment and sent two wrong
			// codes, and a database that refuses the check's end.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
			secret := startEnrollment(t, api, client, servertest.MemberPassword)
			failedAt := deployment.Clock.Now()
			saveCodeFailures(t, deployment, member, 2, failedAt)
			deployment.Clock.Advance(time.Minute)
			before := accountRows(t, deployment.DB, member)
			_, err := deployment.DB.Exec(t.Context(), refuseWrites+c.trigger)
			require.NoError(t, err)

			// When they send the right code.
			request := totpRequest(t, api, enrollmentCodePath, "code", deployment.AuthenticatorCode(t, secret))
			got := answerOf(t, client, servertest.ExpectStatus(request, http.StatusInternalServerError))

			// Then nothing changed, and the code, which was right, counts no
			// guess.
			assertProblem(t, unexpectedProblem, got)
			assert.Equal(t, 2, codeAttemptsAt(t, deployment, member, failedAt))
			if c.counts {
				assert.Zero(t, codeAttemptsAt(t, deployment, member, deployment.Clock.Now()))
			}
			after := accountRows(t, deployment.DB, member)
			after[codeAttempts.name] = before[codeAttempts.name]
			assert.Equal(t, before, after)
		})
	}
}

// finishRequest returns a request to api to finish an enrollment with
// token.
func finishRequest(t *testing.T, api *servertest.Copy, token string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(enrollmentFinishPath).String(), `{"token":"`+token+`"}`)
}
