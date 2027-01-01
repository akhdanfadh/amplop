package apitests

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

const (
	maintenanceSettingsPath = maintenancePath + "/settings"
	passwordExpiredType     = "/api/v0/problems/password-expired"
	recoveryRequiredType    = "/api/v0/problems/administrator-recovery-required"
	noPasswordChoiceType    = "/api/v0/problems/no-password-choice"
)

// The audit events of members' passwords after a restore.
const (
	passwordsExpired = "member-passwords-expired"
	passwordsKept    = "passwords-kept"
	passwordsNotKept = "passwords-not-kept"
)

// The answers to a wrong password at sign-in: plain, and for a while after a
// restore expired passwords.
const (
	wrongSignInPlain    = `{"type":"/api/v0/problems/invalid-credentials","status":401,"title":"Sign-in failed","detail":"The email or password is incorrect."}`
	wrongSignInReasoned = `{"type":"/api/v0/problems/invalid-credentials","status":401,"title":"Sign-in failed",
		"detail":"The email or password is incorrect. amplop was recently restored from a backup, so your password might no longer work. If you haven't chosen a new one since, reset your password."}`
)

// maintenanceSettings is what can be done to maintenance, as the API answers
// it.
type maintenanceSettings struct {
	KeepPasswords                 bool     `json:"keepPasswords"`
	AllowedActions                []string `json:"allowedActions"`
	SystemEmailTestedSinceRestore bool     `json:"systemEmailTestedSinceRestore"`
}

// readMaintenanceSettings returns the settings api answers admin.
func readMaintenanceSettings(t *testing.T, api *servertest.Copy, admin *http.Client) maintenanceSettings {
	t.Helper()
	var answer struct{ Data maintenanceSettings }
	getJSON(t, admin, api.URL.JoinPath(maintenanceSettingsPath).String(), http.StatusOK, &answer)
	return answer.Data
}

// choiceRequest returns a request on api that saves whether the end of a
// restore's maintenance keeps members' passwords.
func choiceRequest(t *testing.T, api *servertest.Copy, keep bool) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]bool{"keepPasswords": keep})
	require.NoError(t, err)
	return jsonRequest(t, http.MethodPut, api.URL.JoinPath(maintenanceSettingsPath).String(), string(body))
}

// passTestSinceRestore saves system email on the deployment that passed a test
// message after the restore [startRestoreMaintenance] records.
func passTestSinceRestore(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
	t.Helper()
	useMailServer(t, api, deployment.Admin(t))
	_, err := deployment.DB.Exec(t.Context(), "UPDATE system_email SET tested_at = $1", deployment.Clock.Now().Add(time.Minute))
	require.NoError(t, err)
}

// expirePasswords expires the password of every account with role at the
// deployment's time, as a restore and the end after it do.
func expirePasswords(t *testing.T, deployment *servertest.Deployment, role string) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET password_expired_at = $1 WHERE role = $2", deployment.Clock.Now(), role)
	require.NoError(t, err)
}

// removeMember deletes the template's member, so amplop has none.
func removeMember(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	id := memberID(t, deployment, servertest.MemberEmail)
	for _, statement := range []string{
		"DELETE FROM transient.sessions WHERE user_id = $1",
		"DELETE FROM audit_events WHERE target_user_id = $1 OR actor_user_id = $1",
		"DELETE FROM users WHERE id = $1",
	} {
		_, err := deployment.DB.Exec(t.Context(), statement, id)
		require.NoError(t, err)
	}
}

// expiredEmails returns the emails of the accounts whose password expired, by
// when.
func expiredEmails(t *testing.T, deployment *servertest.Deployment) map[string]time.Time {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT email, password_expired_at FROM users WHERE password_expired_at IS NOT NULL")
	require.NoError(t, err)
	expired := map[string]time.Time{}
	var email string
	var at time.Time
	_, err = pgx.ForEachRow(rows, []any{&email, &at}, func() error {
		expired[email] = at.UTC()
		return nil
	})
	require.NoError(t, err)
	return expired
}

// newEvents returns the actions of the audit events recorded after the first
// before ones, oldest first, nil for none.
func newEvents(t *testing.T, deployment *servertest.Deployment, before int) []string {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT action FROM audit_events ORDER BY id OFFSET $1", before)
	require.NoError(t, err)
	actions, err := pgx.AppendRows([]string(nil), rows, pgx.RowTo[string])
	require.NoError(t, err)
	return actions
}

// After a restore and the end of its maintenance, a member's old password no
// longer lets them in, and they choose a new one through an emailed link; with
// two-factor authentication the code is asked for as ever.
func TestPasswordsAfterRestore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name      string
		twoFactor bool
		step      string
	}{
		{"a member is in with the new password", false, signInCompleteBody},
		{"a member with two-factor goes on to the code", true, signInCodeBody},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a backup of an amplop whose system email had passed a test,
			// restored and recorded.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			mailServer := testedMailServer(t, api, deployment.Admin(t))
			if c.twoFactor {
				enrollTOTP(t, deployment, api, deployment.Member(t), servertest.MemberPassword)
			}
			deployment.Clock.Advance(time.Hour)
			api = restoreBackup(t, deployment, api, true)
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})

			// And an administrator ends maintenance, once a test message passed.
			admin := signInAdmin(t, deployment, api)
			end := func() awayAnswer {
				return answerOf(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
			}
			refused := end()
			require.Equal(t, http.StatusConflict, refused.status, "body: %s", refused.body)
			deployment.Clock.Advance(time.Minute)
			status, body := sendRequest(t, admin, testMessageRequest(t, api, "check@example.com"))
			require.Less(t, status, 300, "body: %s", body)
			require.Equal(t, http.StatusNoContent, end().status)

			// When the member signs in with the password they had.
			got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword))

			// Then
			assertProblem(t, `{"type":"`+passwordExpiredType+`","status":403,"title":"Password expired",
				"detail":"Your password no longer works, because amplop was restored from a backup. Choose a new one through a link sent to your email address."}`, got)

			// And the link they ask for lets them choose one that works.
			assertProblem(t, wrongSignInReasoned, answerOf(t, deployment.Client, signInRequest(t, api, servertest.MemberEmail, "a wrong password")))
			secret := sendResetLink(t, deployment, api, mailServer)
			status, body = sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			status, body = postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, chosenPassword)
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			assert.JSONEq(t, c.step, string(body))

			// And once the last member has chosen, a wrong password reads as ever.
			assertProblem(t, wrongSignInPlain, answerOf(t, deployment.Client, signInRequest(t, api, servertest.MemberEmail, "a wrong password")))
		})
	}
}

// Only someone who knows an expired password reads that it is, after what else
// keeps them out, and before the code step. It counts as no failure and opens
// nothing.
func TestExpiredPasswordSignIn(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name, email, password string
		// given runs on the account, whose password expired.
		given   string
		problem string
		status  int
		counted int
	}{
		{"a wrong password reads as wrong", servertest.MemberEmail, "a wrong password", "", invalidCredentialsType, http.StatusUnauthorized, 1},
		{"a deactivated member reads that they are", servertest.MemberEmail, servertest.MemberPassword, deactivateMember, accountDeactivatedType, http.StatusForbidden, 0},
		{"a member during maintenance reads of that", servertest.MemberEmail, servertest.MemberPassword,
			"UPDATE maintenance SET active = true, reason = 'restore' WHERE $1::bigint > 0", underMaintenanceType, http.StatusForbidden, 0},
		{"a member with two-factor is refused before the code", servertest.MemberEmail, servertest.MemberPassword,
			"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id) VALUES ($1, '1', 'ciphertext', now(), now(), gen_random_uuid())",
			passwordExpiredType, http.StatusForbidden, 0},
		{"an administrator is sent to the server", servertest.AdminEmail, servertest.AdminPassword, "", recoveryRequiredType, http.StatusForbidden, 0},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an account whose password expired.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			expirePasswords(t, deployment, "member")
			expirePasswords(t, deployment, "admin")
			if c.given != "" {
				_, err := deployment.DB.Exec(t.Context(), c.given, memberID(t, deployment, c.email))
				require.NoError(t, err)
			}
			sessions := countRows(t, deployment, "transient.sessions")

			// When someone signs in to it.
			got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, c.email, c.password))

			// Then
			require.Equal(t, c.status, got.status, "body: %s", got.body)
			typ, _ := problemOf(t, got.body)
			assert.Equal(t, c.problem, typ)
			assert.Empty(t, got.header.Values("Set-Cookie"))
			assert.Equal(t, sessions, countRows(t, deployment, "transient.sessions"))
			assert.Zero(t, countRows(t, deployment, "transient.sign_in_challenges"))
			assert.Equal(t, c.counted, countAttempts(t, deployment, signInAttempts))
		})
	}
}

// A session of an account whose password expired opens nothing, e.g. one a
// copy that had not stopped yet saved beside the restore.
func TestExpiredPasswordSession(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		role   string
		signIn func(*servertest.Deployment, testing.TB) *http.Client
	}{
		{"member", (*servertest.Deployment).Member},
		// Maintenance keeps a member out anyway, but not an administrator.
		{"admin", (*servertest.Deployment).Admin},
	} {
		t.Run(c.role, func(t *testing.T) {
			t.Parallel()
			// Given an account signed in.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			client := c.signIn(deployment, t)
			require.Equal(t, http.StatusOK, statusOf(t, client, api, "/api/v0/sessions/current"))

			// When its password expires.
			expirePasswords(t, deployment, c.role)

			// Then
			assert.Equal(t, http.StatusUnauthorized, statusOf(t, client, api, "/api/v0/sessions/current"))
		})
	}
}

// A deactivated member whose password expired still needs a new one once an
// administrator has reactivated them.
func TestExpiredPasswordReactivated(t *testing.T) {
	t.Parallel()
	// Given a deactivated member whose password expired.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	id := memberID(t, deployment, servertest.MemberEmail)
	_, err := deployment.DB.Exec(t.Context(), deactivateMember, id)
	require.NoError(t, err)
	expirePasswords(t, deployment, "member")

	// When an administrator reactivates them.
	status, body := changeMember(t, api, deployment.Admin(t), id, "reactivate")
	require.Equal(t, http.StatusOK, status, "body: %s", body)

	// Then their old password still signs nobody in.
	got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword))
	require.Equal(t, http.StatusForbidden, got.status, "body: %s", got.body)
	typ, _ := problemOf(t, got.body)
	assert.Equal(t, passwordExpiredType, typ)
}

// A restore stops the password of an administrator whom it alone would let in,
// before anyone can use it: they set a new one on the server. One who began a
// two-factor setup and never confirmed it is one of them.
// [TestMaintenanceAfterRestore] signs one with two-factor in as before.
func TestAdminPasswordAfterRestore(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name    string
		started bool
	}{
		{"without two-factor", false},
		{"with a setup never confirmed", true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given the backup of such an administrator's amplop, restored and
			// recorded.
			deployment, api, admin := adminWithoutTOTP(t)
			if c.started {
				startEnrollment(t, api, admin, firstAdminPassword)
			}
			api = restoreBackup(t, deployment, api, true)

			// When they sign in.
			got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, firstAdminEmail, firstAdminPassword))

			// Then
			assertProblem(t, `{"type":"`+recoveryRequiredType+`","status":403,"title":"Administrator recovery required",
				"detail":"Your password no longer works, because amplop was restored from a backup. To set a new one, see \"Administrator recovery\" in amplop's self-hosting guide."}`, got)

			// And after recover-admin the new password lets them in.
			_, err := deployment.RecoverAdmin(t, firstAdminEmail, recoveryPassword+"\n")
			require.NoError(t, err)
			status, body := postSignIn(t, api, servertest.NewClient(t), firstAdminEmail, recoveryPassword)
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			assert.JSONEq(t, signInCompleteBody, string(body))
		})
	}
}

// An administrator whose password a restore stopped can also replace it through
// an emailed link, once maintenance has ended and if their address is verified.
func TestAdminPasswordReset(t *testing.T) {
	t.Parallel()
	// Given a verified administrator whose password expired.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	expirePasswords(t, deployment, "admin")
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = $1 WHERE role = 'admin'", deployment.Clock.Now())
	require.NoError(t, err)
	askResetLink(t, deployment, api, servertest.AdminEmail)
	deployment.WaitForJobs(t)
	require.Len(t, mailServer.Messages(), 1)
	secret := linkSecret(t, mailServer.Messages()[0], resetPasswordPath)

	// When they choose a new one with it.
	status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.AdminEmail, chosenPassword))
	require.Equal(t, http.StatusOK, status, "body: %s", body)

	// Then it signs in, up to the code.
	status, body = postSignIn(t, api, servertest.NewClient(t), servertest.AdminEmail, chosenPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.JSONEq(t, signInCodeBody, string(body))
}

// While a restore expired passwords lately, a wrong password reads why it may
// be wrong, word for word the same for every address, so it tells nobody which
// has an account.
func TestWrongPasswordAfterRestore(t *testing.T) {
	t.Parallel()
	// Given a member whose password expired just less than
	// [session.RestoreExplainedFor] ago.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	expirePasswords(t, deployment, "member")
	deployment.Clock.Advance(session.RestoreExplainedFor - time.Second)

	for name, email := range map[string]string{
		"a member": servertest.MemberEmail, "an administrator": servertest.AdminEmail, "nobody": "nobody@example.org",
	} {
		t.Run(name, func(t *testing.T) {
			// When someone types a wrong password for email.
			got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, email, "a wrong password"))

			// Then
			assertProblem(t, wrongSignInReasoned, got)
		})
	}
}

// The reason also shows when only an administrator's password expired, e.g. on a
// server with no member.
func TestWrongPasswordAdminExpired(t *testing.T) {
	t.Parallel()
	// Given
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	removeMember(t, deployment)
	expirePasswords(t, deployment, "admin")

	// When the administrator types a wrong password.
	got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, servertest.AdminEmail, "a wrong password"))

	// Then
	assertProblem(t, wrongSignInReasoned, got)
}

// A wrong password reads as ever when no restore is the likely reason, or when
// no reset link could be asked for.
func TestWrongPasswordPlain(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		given func(*testing.T, *servertest.Deployment)
	}{
		{"no password expired", func(*testing.T, *servertest.Deployment) {}},
		{"only a deactivated member's did", func(t *testing.T, deployment *servertest.Deployment) {
			expirePasswords(t, deployment, "member")
			_, err := deployment.DB.Exec(t.Context(), deactivateMember, memberID(t, deployment, servertest.MemberEmail))
			require.NoError(t, err)
		}},
		{"it was too long ago", func(t *testing.T, deployment *servertest.Deployment) {
			expirePasswords(t, deployment, "member")
			deployment.Clock.Advance(session.RestoreExplainedFor)
		}},
		{"amplop is under maintenance", func(t *testing.T, deployment *servertest.Deployment) {
			expirePasswords(t, deployment, "member")
			startMaintenance(t, deployment)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			c.given(t, deployment)

			// When
			got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, "a wrong password"))

			// Then
			assertProblem(t, wrongSignInPlain, got)
		})
	}
}

// A sign-in that can't read whether a restore expired passwords still answers
// that the password is wrong, and logs why it says no more.
func TestWrongPasswordReasonUnread(t *testing.T) {
	t.Parallel()
	// Given an expired password, and then a database without the state.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	expirePasswords(t, deployment, "member")
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE maintenance RENAME TO gone")
	require.NoError(t, err)

	// When
	got := answerOf(t, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, "a wrong password"))

	// Then
	assertProblem(t, wrongSignInPlain, got)
	assert.Contains(t, api.Logs(), "cannot read whether a restore expired passwords")
	assert.Contains(t, api.Logs(), "read maintenance and recent expiries: ")
}

// A password that stops being right between its check and the member's lock is
// answered as a wrong one is, with the same reason.
func TestPasswordReplacedDuringSignIn(t *testing.T) {
	t.Parallel()
	// Given expired passwords, and a sign-in that waits for the member's row.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	expirePasswords(t, deployment, "member")
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
	var got awayAnswer
	signedIn := postgrestest.Blocked(t, deployment.DB,
		sendInto(&got, servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword)),
		"the sign-in did not wait for the member's row")

	// When the password is replaced first.
	_, err := holder.Exec(t.Context(), "UPDATE users SET password_hash = (SELECT password_hash FROM users WHERE role = 'admin') WHERE email = $1", servertest.MemberEmail)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, signedIn, "the sign-in did not end"))

	// Then
	assertProblem(t, wrongSignInReasoned, got)
}

// maintenanceCase is a state of amplop, what an administrator reads they can do
// about maintenance then, and what an end does.
type maintenanceCase struct {
	name  string
	given func(*testing.T, *servertest.Deployment, *servertest.Copy)
	reads maintenanceSettings
	// refused says that the end needs a test message first.
	refused bool
	expires bool     // the member's password
	records []string // the end's events
}

// keepPasswords saves the choice to keep passwords straight in the database.
func keepPasswords(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), "UPDATE maintenance SET keep_passwords = true")
	require.NoError(t, err)
}

// What the settings offer is what the server then accepts: an end is refused
// only while it would expire an active member's password and no test message has
// passed since the restore. The end after a restore expires every member's
// password, a deactivated one's too, and no administrator's, unless passwords
// are kept. Ending again changes and records nothing.
func TestMaintenanceSettings(t *testing.T) {
	t.Parallel()
	const end, choose = "end", "choose-passwords"
	ended := []string{maintenanceEnded}
	endedExpired := []string{maintenanceEnded, passwordsExpired}
	for _, c := range []maintenanceCase{
		{
			name:  "no maintenance",
			given: func(*testing.T, *servertest.Deployment, *servertest.Copy) {},
			reads: maintenanceSettings{AllowedActions: []string{"start"}},
		},
		{
			name: "by hand, untested",
			given: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				startMaintenance(t, deployment)
			},
			reads:   maintenanceSettings{AllowedActions: []string{end}},
			records: ended,
		},
		{
			name: "by hand, tested, never restored",
			given: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
				startMaintenance(t, deployment)
				passTestSinceRestore(t, deployment, api)
			},
			reads:   maintenanceSettings{AllowedActions: []string{end}},
			records: ended,
		},
		{
			name: "after a restore, no system email",
			given: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				startRestoreMaintenance(t, deployment)
			},
			reads:   maintenanceSettings{AllowedActions: []string{choose}},
			refused: true,
		},
		{
			name: "after a restore, tested only before it",
			given: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
				startRestoreMaintenance(t, deployment)
				useMailServer(t, api, deployment.Admin(t))
				markTested(t, deployment)
			},
			reads:   maintenanceSettings{AllowedActions: []string{choose}},
			refused: true,
		},
		{
			name: "after a restore, saved since, untested",
			given: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
				startRestoreMaintenance(t, deployment)
				useMailServer(t, api, deployment.Admin(t))
			},
			reads:   maintenanceSettings{AllowedActions: []string{choose}},
			refused: true,
		},
		{
			name: "after a restore, tested since",
			given: func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) {
				startRestoreMaintenance(t, deployment)
				passTestSinceRestore(t, deployment, api)
			},
			reads:   maintenanceSettings{AllowedActions: []string{end, choose}, SystemEmailTestedSinceRestore: true},
			expires: true,
			records: endedExpired,
		},
		{
			name: "after a restore, passwords kept, untested",
			given: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				startRestoreMaintenance(t, deployment)
				keepPasswords(t, deployment)
			},
			reads:   maintenanceSettings{KeepPasswords: true, AllowedActions: []string{end, choose}},
			records: ended,
		},
		{
			name: "after a restore, a deactivated member only, untested",
			given: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				startRestoreMaintenance(t, deployment)
				_, err := deployment.DB.Exec(t.Context(), deactivateMember, memberID(t, deployment, servertest.MemberEmail))
				require.NoError(t, err)
			},
			reads:   maintenanceSettings{AllowedActions: []string{end, choose}},
			expires: true,
			records: endedExpired,
		},
		{
			name: "after a restore, no member, untested",
			given: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				startRestoreMaintenance(t, deployment)
				removeMember(t, deployment)
			},
			reads:   maintenanceSettings{AllowedActions: []string{end}},
			records: ended,
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			c.given(t, deployment, api)
			events := auditEventCount(t, deployment)

			// When an administrator reads the settings, and ends maintenance.
			read := readMaintenanceSettings(t, api, admin)
			got := answerOf(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))

			// Then
			assert.Equal(t, c.reads, read)
			assert.Equal(t, c.records, newEvents(t, deployment, events))
			if c.refused {
				assertProblem(t, `{"type":"`+systemEmailNotTestedType+`","status":409,"title":"System email not tested",
					"detail":"Send a test message that passes before ending maintenance. Or choose to keep the old passwords, but only if the backup has everyone's newest one."}`, got)
				assert.True(t, underMaintenance(t, api))
				assert.Empty(t, expiredEmails(t, deployment))
				return
			}
			require.Equal(t, http.StatusNoContent, got.status, "body: %s", got.body)
			want := map[string]time.Time{}
			if c.expires {
				want[servertest.MemberEmail] = deployment.Clock.Now()
			}
			assert.Equal(t, want, expiredEmails(t, deployment))
			after := readMaintenanceSettings(t, api, admin)
			assert.False(t, after.KeepPasswords)
			assert.Equal(t, []string{"start"}, after.AllowedActions)

			// And again
			deployment.Clock.Advance(time.Minute)
			events = auditEventCount(t, deployment)
			status, body := sendRequest(t, admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))
			require.Equal(t, http.StatusNoContent, status, "body: %s", body)
			assert.Equal(t, want, expiredEmails(t, deployment))
			assert.Empty(t, newEvents(t, deployment, events))
		})
	}
}

// An end that keeps passwords gives back none that an earlier restore expired.
func TestMaintenanceEndKeepsExpired(t *testing.T) {
	t.Parallel()
	// Given a member whose password expired before another restore, and
	// passwords kept.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	expirePasswords(t, deployment, "member")
	before := expiredEmails(t, deployment)
	require.Len(t, before, 1)
	deployment.Clock.Advance(time.Hour)
	startRestoreMaintenance(t, deployment)
	keepPasswords(t, deployment)

	// When
	status, body := sendRequest(t, deployment.Admin(t), maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))

	// Then
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	assert.Equal(t, before, expiredEmails(t, deployment))
}

// Both events of an end name the administrator who ended maintenance, and no
// account.
func TestMaintenanceEndPasswordsEvent(t *testing.T) {
	t.Parallel()
	// Given an end that expires passwords.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startRestoreMaintenance(t, deployment)
	passTestSinceRestore(t, deployment, api)
	id := adminID(t, deployment)

	// When
	status, body := sendRequest(t, deployment.Admin(t), maintenanceSave(t, api, endBody(t, servertest.AdminPassword)))

	// Then
	require.Equal(t, http.StatusNoContent, status, "body: %s", body)
	want := []maintenanceEvent{{Actor: &id, At: deployment.Clock.Now()}}
	assert.Equal(t, want, maintenanceEvents(t, deployment, maintenanceEnded))
	assert.Equal(t, want, maintenanceEvents(t, deployment, passwordsExpired))
}

// An administrator changes the choice about passwords until maintenance ends.
// Each change answers what can be done then and is recorded with their name;
// choosing what is chosen changes and records nothing.
func TestMaintenanceSettingsSave(t *testing.T) {
	t.Parallel()
	// Given amplop under maintenance after a restore.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	id := adminID(t, deployment)
	startRestoreMaintenance(t, deployment)
	kept := maintenanceSettings{KeepPasswords: true, AllowedActions: []string{"end", "choose-passwords"}}
	notKept := maintenanceSettings{AllowedActions: []string{"choose-passwords"}}

	for _, c := range []struct {
		name   string
		keep   bool
		want   maintenanceSettings
		record string // the event, empty for none
	}{
		{"what a restore starts with", false, notKept, ""},
		{"kept", true, kept, passwordsKept},
		{"kept again", true, kept, ""},
		{"taken back", false, notKept, passwordsNotKept},
	} {
		t.Run(c.name, func(t *testing.T) {
			deployment.Clock.Advance(time.Minute)
			events := auditEventCount(t, deployment)

			// When
			status, body := sendRequest(t, admin, choiceRequest(t, api, c.keep))

			// Then
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			var saved struct{ Data maintenanceSettings }
			require.NoError(t, json.Unmarshal(body, &saved))
			assert.Equal(t, c.want, saved.Data)
			assert.Equal(t, c.want, readMaintenanceSettings(t, api, admin))
			if c.record == "" {
				assert.Empty(t, newEvents(t, deployment, events))
				return
			}
			assert.Equal(t, []string{c.record}, newEvents(t, deployment, events))
			assert.Equal(t, []maintenanceEvent{{Actor: &id, At: deployment.Clock.Now()}}, maintenanceEvents(t, deployment, c.record))
		})
	}
	assert.Empty(t, expiredEmails(t, deployment))
}

// Without passwords to decide on, a choice is refused and saves nothing.
func TestMaintenanceSettingsRefused(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		given func(*testing.T, *servertest.Deployment)
	}{
		{"no maintenance", func(*testing.T, *servertest.Deployment) {}},
		{"maintenance started by hand", startMaintenance},
		{"a restore's with no member", func(t *testing.T, deployment *servertest.Deployment) {
			startRestoreMaintenance(t, deployment)
			removeMember(t, deployment)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			c.given(t, deployment)
			before, events := readMaintenanceSettings(t, api, admin), auditEventCount(t, deployment)

			// When
			got := answerOf(t, admin, choiceRequest(t, api, true))

			// Then
			assertProblem(t, `{"type":"`+noPasswordChoiceType+`","status":409,"title":"No choice about passwords",
				"detail":"What happens to passwords can be chosen only during maintenance after a restore, while amplop has members."}`, got)
			assert.Equal(t, before, readMaintenanceSettings(t, api, admin))
			assert.Empty(t, newEvents(t, deployment, events))
		})
	}
}

// Only an administrator reads what can be done to maintenance, or chooses.
func TestMaintenanceSettingsMember(t *testing.T) {
	t.Parallel()
	// Given a signed-in member, without maintenance, which would refuse them for
	// itself.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)

	for name, request := range map[string]*http.Request{
		"reading":  emptyRequest(t, api, http.MethodGet, maintenanceSettingsPath),
		"choosing": choiceRequest(t, api, true),
	} {
		t.Run(name, func(t *testing.T) {
			// When
			status, body := sendRequest(t, member, request)

			// Then
			require.Equal(t, http.StatusForbidden, status, "body: %s", body)
			typ, _ := problemOf(t, body)
			assert.Equal(t, "/api/v0/problems/forbidden", typ)
		})
	}
}

// A restore starts with passwords not kept, also when its backup was made while
// they were, and a test message that passed before it does not count.
func TestMaintenanceSettingsAfterRestore(t *testing.T) {
	t.Parallel()
	// Given a restore's maintenance with passwords kept and a passed test.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startRestoreMaintenance(t, deployment)
	passTestSinceRestore(t, deployment, api)
	keepPasswords(t, deployment)
	deployment.Clock.Advance(time.Hour)

	// When its backup is restored and recorded.
	api = restoreBackup(t, deployment, api, true)

	// Then
	assert.Equal(t, maintenanceSettings{AllowedActions: []string{"choose-passwords"}},
		readMaintenanceSettings(t, api, signInAdmin(t, deployment, api)))
	assert.Empty(t, expiredEmails(t, deployment), "the administrator has two-factor")
}

// amplop end-maintenance carries out the choice saved in the app, and its
// answer says what becomes of each password; an end that the app would refuse
// it refuses too, with what to do.
func TestEndMaintenancePasswords(t *testing.T) {
	t.Parallel()
	const (
		check = `
Members, registration, and system email are as they were when the backup
was made: check them in the app. If system email has passed a test, amplop
now emails everyone who is active and wasn't emailed about the restore yet.
`
		untested = "amplop is still under maintenance: members choose a new password through an emailed link, and system email has passed no test message since the restore. "
		orKeep   = "If the backup has everyone's newest password, e.g. after a planned move, you can keep the old ones instead, on the page Restored from a backup"
	)
	tested := func(t *testing.T, deployment *servertest.Deployment) {
		t.Helper()
		passTestSinceRestore(t, deployment, deployment.StartCopy(t, servertest.CopyOptions{}))
	}
	adminStopped := func(t *testing.T, deployment *servertest.Deployment) {
		t.Helper()
		expirePasswords(t, deployment, "admin")
	}
	memberStopped := func(t *testing.T, deployment *servertest.Deployment) {
		t.Helper()
		expirePasswords(t, deployment, "member")
	}
	for _, c := range []struct {
		name    string
		given   []func(*testing.T, *servertest.Deployment)
		output  string
		refusal string
		expired []string
		records []string
	}{
		{
			name:    "passwords stop",
			given:   []func(*testing.T, *servertest.Deployment){tested},
			output:  "Done. Maintenance has ended. Members choose a new password, through an\nemailed link, before they can sign in again.\n" + check,
			expired: []string{servertest.MemberEmail},
			records: []string{maintenanceEnded, passwordsExpired},
		},
		{
			name:    "passwords stop, and an earlier restore stopped the member's",
			given:   []func(*testing.T, *servertest.Deployment){tested, memberStopped},
			output:  "Done. Maintenance has ended. Members choose a new password, through an\nemailed link, before they can sign in again.\n" + check,
			expired: []string{servertest.MemberEmail},
			records: []string{maintenanceEnded, passwordsExpired},
		},
		{
			name:  "passwords stop, and the administrator's has",
			given: []func(*testing.T, *servertest.Deployment){tested, adminStopped},
			output: "Done. Maintenance has ended. Members choose a new password, through an\nemailed link, before they can sign in again. " +
				"The administrator needs a\nnew password too: run amplop recover-admin <email>.\n" + check,
			expired: []string{servertest.MemberEmail, servertest.AdminEmail},
			records: []string{maintenanceEnded, passwordsExpired},
		},
		{
			name:    "passwords kept",
			given:   []func(*testing.T, *servertest.Deployment){keepPasswords},
			output:  "Done. Maintenance has ended. Members can sign in again, with the\npassword they had when the backup was made.\n" + check,
			records: []string{maintenanceEnded},
		},
		{
			name:    "no member",
			given:   []func(*testing.T, *servertest.Deployment){removeMember},
			output:  "Done. Maintenance has ended, and everyone can use amplop again.\n" + check,
			records: []string{maintenanceEnded},
		},
		{
			name:    "no member, and the administrator's has stopped",
			given:   []func(*testing.T, *servertest.Deployment){removeMember, adminStopped},
			output:  "Done. Maintenance has ended. The administrator needs a new password to\nsign in: run amplop recover-admin <email>.\n" + check,
			expired: []string{servertest.AdminEmail},
			records: []string{maintenanceEnded},
		},
		{
			name:    "untested",
			refusal: untested + "Sign in to the app, send a test message in System email, and run this again. " + orKeep,
		},
		{
			name:    "untested, and the administrator's has stopped",
			given:   []func(*testing.T, *servertest.Deployment){adminStopped},
			refusal: untested + "The administrator's password no longer works, so first run amplop recover-admin <email>. Then sign in to the app, send a test message in System email, and run this again. " + orKeep,
			expired: []string{servertest.AdminEmail},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given amplop under maintenance after a restore.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			startRestoreMaintenance(t, deployment)
			for _, given := range c.given {
				given(t, deployment)
			}
			events := auditEventCount(t, deployment)

			// When the operator ends it.
			output, err := deployment.EndMaintenance(t)

			// Then
			if c.refusal != "" {
				require.EqualError(t, err, c.refusal)
			} else {
				require.NoError(t, err)
			}
			assert.Equal(t, c.output, output)
			var expired []string
			for email := range expiredEmails(t, deployment) {
				expired = append(expired, email)
			}
			assert.ElementsMatch(t, c.expired, expired)
			assert.Equal(t, c.records, newEvents(t, deployment, events))
			for _, event := range maintenanceEvents(t, deployment, passwordsExpired) {
				assert.Equal(t, maintenanceEvent{At: deployment.Clock.Now()}, event)
			}
		})
	}
}

// Keeping members' passwords gives an administrator no stopped one back.
func TestEndMaintenanceAdminStaysStopped(t *testing.T) {
	t.Parallel()
	// Given a restore's maintenance that keeps passwords, and an administrator
	// whose own the restore stopped.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	startRestoreMaintenance(t, deployment)
	expirePasswords(t, deployment, "admin")
	keepPasswords(t, deployment)
	before := expiredEmails(t, deployment)

	// When
	_, err := deployment.EndMaintenance(t)

	// Then
	require.NoError(t, err)
	assert.Equal(t, before, expiredEmails(t, deployment))
}

// An end takes the administrator's row before any member's, as the package
// comment of internal/infra/postgres orders: while it waits for the
// administrator's, nobody waits for it.
func TestMaintenanceEndLockOrder(t *testing.T) {
	t.Parallel()
	// Given an end that waits for the administrator's row, which amplop
	// recover-admin locks.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	startRestoreMaintenance(t, deployment)
	passTestSinceRestore(t, deployment, api)
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.AdminEmail)
	var got awayAnswer
	ended := postgrestest.Blocked(t, deployment.DB,
		sendInto(&got, deployment.Admin(t), maintenanceSave(t, api, endBody(t, servertest.AdminPassword))),
		"the end did not wait for the administrator's row")

	// When another transaction takes the member's row.
	_, err := holder.Exec(t.Context(), "SELECT id FROM users WHERE email = $1 FOR UPDATE NOWAIT", servertest.MemberEmail)

	// Then it is free, and the end goes on afterwards.
	require.NoError(t, err)
	require.NoError(t, holder.Rollback(t.Context()))
	require.NoError(t, postgrestest.Receive(t, ended, "the end did not end"))
	assert.Equal(t, http.StatusNoContent, got.status, "body: %s", got.body)
}

// What an administrator and a member do at the moment of an end waits its turn:
// nothing deadlocks, the member is not let in with the old password, and a
// choice that comes too late is refused.
func TestMaintenanceEndCrowd(t *testing.T) {
	t.Parallel()
	type crowdRequest struct {
		name    string
		client  *http.Client
		request *http.Request
		want    int
	}
	// NOTE: each request that waits holds one of the copy's connections, and
	// on a machine with four processors or fewer a copy has only four
	// (pgxpool's default). A fifth would wait for a connection, never for the
	// lock, so the crowd comes in two rows, by the row it waits for.
	for _, c := range []struct {
		name   string
		behind func(*testing.T, *servertest.Deployment, *servertest.Copy, *http.Client) []crowdRequest
	}{
		{"for the member's row", func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, admin *http.Client) []crowdRequest {
			t.Helper()
			return []crowdRequest{
				{"the sign-in", servertest.NewClient(t), signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword), http.StatusForbidden},
				{"the deactivation", admin, changeRequest(t, api, memberID(t, deployment, servertest.MemberEmail), "deactivate"), http.StatusOK},
			}
		}},
		{"for the maintenance row", func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, admin *http.Client) []crowdRequest {
			t.Helper()
			return []crowdRequest{
				{"the choice", admin, choiceRequest(t, api, true), http.StatusConflict},
				{"the second end", admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)), http.StatusNoContent},
			}
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given an end that waits for the member's row, and behind it the
			// requests that wait c.name.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin := deployment.Admin(t)
			startRestoreMaintenance(t, deployment)
			passTestSinceRestore(t, deployment, api)
			holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
			requests := append([]crowdRequest{
				{"the end", admin, maintenanceSave(t, api, endBody(t, servertest.AdminPassword)), http.StatusNoContent},
			}, c.behind(t, deployment, api, admin)...)
			got := make([]awayAnswer, len(requests))
			var waiting []<-chan error
			for i, r := range requests {
				waiting = append(waiting, postgrestest.Blocked(t, deployment.DB, sendInto(&got[i], r.client, r.request), "%s did not wait", r.name))
			}

			// When the row is let go.
			require.NoError(t, holder.Rollback(t.Context()))
			for i, done := range waiting {
				require.NoError(t, postgrestest.Receive(t, done, "%s did not end", requests[i].name))
			}

			// Then
			for i, r := range requests {
				assert.Equal(t, r.want, got[i].status, "%s: %s", r.name, got[i].body)
			}
			assert.Equal(t, map[string]time.Time{servertest.MemberEmail: deployment.Clock.Now()}, expiredEmails(t, deployment))
			assert.Len(t, maintenanceEvents(t, deployment, passwordsExpired), 1)
			assert.Empty(t, maintenanceEvents(t, deployment, passwordsKept))
		})
	}
}

// Settings that can't be read whole answer 500, and the log names what failed.
func TestMaintenanceSettingsUnread(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, change, logged string }{
		{"the choice", "ALTER TABLE maintenance RENAME COLUMN keep_passwords TO gone", "read maintenance: "},
		{"system email", "ALTER TABLE system_email RENAME TO gone", "system email"},
		{"the last restore", "ALTER TABLE database_generation RENAME TO gone", "read the last restore: "},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a database without c.name.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			_, err := deployment.DB.Exec(t.Context(), c.change)
			require.NoError(t, err)

			// When
			got := answerOf(t, deployment.Admin(t),
				servertest.ExpectStatus(emptyRequest(t, api, http.MethodGet, maintenanceSettingsPath), http.StatusInternalServerError))

			// Then
			require.Equal(t, http.StatusInternalServerError, got.status, "body: %s", got.body)
			assert.Contains(t, api.Logs(), c.logged)
		})
	}
}

// amplop end-maintenance that can't read whose passwords it decides on ends
// nothing.
func TestEndMaintenanceMembersUnread(t *testing.T) {
	t.Parallel()
	// Given a restore's maintenance, and a database without its accounts.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	startRestoreMaintenance(t, deployment)
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE users RENAME TO gone")
	require.NoError(t, err)

	// When
	output, err := deployment.EndMaintenance(t)

	// Then
	require.ErrorContains(t, err, "read whose passwords an end decides on: ")
	assert.Empty(t, output)
	assert.Equal(t, 1, savedRows(t, deployment, "SELECT count(*) FROM maintenance WHERE active"))
}
