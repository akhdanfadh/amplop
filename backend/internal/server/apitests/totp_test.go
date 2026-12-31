package apitests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"testing"
	"time"

	"github.com/pquerna/otp"
	otptotp "github.com/pquerna/otp/totp"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// Two-factor's operations, under the API's address.
const (
	totpPath              = "/api/v0/totp"
	enrollmentPath        = totpPath + "/enrollment"
	enrollmentCodePath    = totpPath + "/enrollment/code"
	enrollmentFinishPath  = totpPath + "/enrollment/finish"
	waitingCodesPath      = totpPath + "/backup-codes/waiting"
	replacementPath       = totpPath + "/backup-codes"
	replacementFinishPath = totpPath + "/backup-codes/finish"
	disablePath           = totpPath + "/disable"
	offerStopPath         = totpPath + "/offer/stop"
)

// The refusals several of two-factor's operations answer, or of those that
// ask for the account's password, whole, so a body that held more, e.g. the
// code sent, fails its test.
const (
	alreadyOnProblem         = `{"type":"/api/v0/problems/totp-already-on","status":409,"title":"Two-factor authentication already on","detail":"An authenticator is already confirmed for this account."}`
	notPendingProblem        = `{"type":"/api/v0/problems/totp-not-pending","status":409,"title":"Enrollment not started","detail":"Start two-factor setup first."}`
	enrollmentExpiredProblem = `{"type":"/api/v0/problems/totp-enrollment-expired","status":409,"title":"Enrollment expired","detail":"This setup expired after 15 minutes. Start again."}`
	codeCheckedProblem       = `{"type":"/api/v0/problems/totp-code-checked","status":409,"title":"Code already checked","detail":"Your backup codes are waiting. Show them again to finish setup."}`
	notWaitingProblem        = `{"type":"/api/v0/problems/backup-codes-not-waiting","status":409,"title":"Backup codes not waiting","detail":"These backup codes are no longer waiting to be saved."}`
	wrongPasswordProblem     = `{"type":"/api/v0/problems/invalid-password","status":422,"title":"Incorrect password","detail":"The password is incorrect. Enter the one you sign in with.",
		"errors":[{"location":"body.currentPassword","message":"The password is incorrect. Enter the one you sign in with."}]}`
	missingPasswordProblem = `{"type":"/api/v0/problems/validation-error","status":422,"title":"Invalid request","detail":"Correct the rejected request inputs.",
		"errors":[{"location":"body.currentPassword","message":"This field is required."}]}`
	passwordThrottledProblem = `{"type":"/api/v0/problems/sign-in-throttled","status":429,"title":"Too many attempts","detail":"Too many failed attempts."}`
	codesThrottledProblem    = `{"type":"/api/v0/problems/totp-throttled","status":429,"title":"Too many code attempts","detail":"Too many failed code attempts."}`
	longCodeProblem          = `{"type":"/api/v0/problems/validation-error","status":422,"title":"Invalid request","detail":"Correct the rejected request inputs.",
		"errors":[{"location":"body.code","message":"Use at most 6 characters."}]}`
	unexpectedProblem = `{"type":"/api/v0/problems/internal-error","status":500,"title":"Internal error","detail":"Something went wrong on our side."}`
)

// enrollmentLifetime is how long an unfinished enrollment lasts from its
// start, and replaced backup codes wait: totp's EnrollmentLifetime, which
// startTOTPEnrollment's description states.
const enrollmentLifetime = 15 * time.Minute

// codeFailures is how many wrong codes an account may send in 15 minutes:
// totp's shortLimit.
const codeFailures = 5

// dailyCodeFailures is how many wrong codes an account may send in 24
// hours: totp's longLimit.
const dailyCodeFailures = 20

// backupSetSize is how many backup codes a set has: totp's BackupSetSize.
const backupSetSize = 10

// damageSecrets makes every saved authenticator secret one that no key
// opens.
const damageSecrets = "UPDATE user_totp SET secret_ciphertext = 'damaged'"

// deactivateMember deactivates a member, as an administrator does.
const deactivateMember = "UPDATE users SET deactivated_at = created_at WHERE id = $1"

// refuseWrites makes a trigger function that refuses the write it is fired
// for, and refuseFactorCommit a trigger that refuses with it the commit of a
// transaction that deleted an authenticator.
const (
	refuseWrites = `CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`
	refuseFactorCommit = "CREATE CONSTRAINT TRIGGER refuse_write AFTER DELETE ON user_totp DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()"
)

// totpMember is a member and where they are signed in. With two-factor on it
// is a minute after their enrollment, so the authenticator shows a code
// amplop has not taken yet; without it, secret and backupCodes are empty.
type totpMember struct {
	deployment  *servertest.Deployment
	api         *servertest.Copy
	client      *http.Client
	id          int64
	secret      string
	backupCodes []string
}

// newMember returns the template's member with nothing of two-factor set up,
// on a deployment and a copy of the test's own.
func newMember(t *testing.T) totpMember {
	t.Helper()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	return totpMember{
		deployment: deployment,
		api:        deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime}),
		client:     deployment.Member(t),
		id:         memberID(t, deployment, servertest.MemberEmail),
	}
}

// newTOTPMember returns [newMember]'s member with two-factor on.
func newTOTPMember(t *testing.T) totpMember {
	t.Helper()
	m := newMember(t)
	m.secret, m.backupCodes = enrollTOTP(t, m.deployment, m.api, m.client, servertest.MemberPassword)
	m.deployment.Clock.Advance(time.Minute)
	return m
}

// code returns the code the member's authenticator shows.
func (m totpMember) code(t *testing.T) string {
	t.Helper()
	return m.deployment.AuthenticatorCode(t, m.secret)
}

// totpRequest returns a request to api's two-factor operation that takes a
// body of field with value, at path.
func totpRequest(t *testing.T, api *servertest.Copy, path, field, value string) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]string{field: value})
	require.NoError(t, err)
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(path).String(), string(body))
}

// cancelRequest returns a request to api to cancel an enrollment.
func cancelRequest(t *testing.T, api *servertest.Copy) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodDelete, api.URL.JoinPath(enrollmentPath).String(), "")
}

// signInWithCode signs the account with email in through api from a new
// browser, with its password and then code, and returns the code step's
// status. [passwordOf] must know the account.
func signInWithCode(t *testing.T, api *servertest.Copy, email, code string) int {
	t.Helper()
	client := servertest.NewClient(t)
	startCodeSignIn(t, api, client, email)
	status, _ := sendRequest(t, client, codeRequest(t, api, code))
	return status
}

// totpStatusBody returns the answer to an account that has not stopped the
// offer, which says two-factor is in state, with left unused backup codes,
// and whether a new set waits to be saved. Setup is offered unless it is on
// (the contract's description of offered).
func totpStatusBody(state string, left int, waiting bool) string {
	return fmt.Sprintf(`{"data":{"status":%q,"backupCodesLeft":%d,"backupCodesWaiting":%t,"offered":%t}}`, state, left, waiting, state != "on")
}

// stoppedStatusBody returns [totpStatusBody]'s answer to an account that has
// stopped the offer.
func stoppedStatusBody(state string, left int, waiting bool) string {
	return fmt.Sprintf(`{"data":{"status":%q,"backupCodesLeft":%d,"backupCodesWaiting":%t,"offered":false}}`, state, left, waiting)
}

// stopOffer stops the two-factor offer of the account client is signed in to
// on api.
func stopOffer(t *testing.T, api *servertest.Copy, client *http.Client) {
	t.Helper()
	status, body := sendJSON(t, client, http.MethodPost, api.URL.JoinPath(offerStopPath).String(), "")
	require.Equal(t, http.StatusOK, status, "body: %s", body)
}

// assertTOTPStatus checks that api answers client's two-factor status with
// want, as [totpStatusBody] gives it.
func assertTOTPStatus(t *testing.T, api *servertest.Copy, client *http.Client, want string) {
	t.Helper()
	status, body := sendJSON(t, client, http.MethodGet, api.URL.JoinPath(totpPath).String(), "")
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, want, string(body))
}

// assertProblem checks that got is the refusal want and nothing more, and
// leaves the browser's cookies alone.
func assertProblem(t *testing.T, want string, got awayAnswer) {
	t.Helper()
	var problem struct{ Status int }
	require.NoError(t, json.Unmarshal([]byte(want), &problem))
	require.Equal(t, problem.Status, got.status, "body: %s", got.body)
	assert.JSONEq(t, want, string(got.body))
	assert.Empty(t, got.header.Values("Set-Cookie"))
}

// shownCodes is the answer that shows new backup codes.
type shownCodes struct {
	BackupCodes []string `json:"backupCodes"`
	Token       string
	ExpiresAt   time.Time `json:"expiresAt"`
}

// shownCodesOf returns the backup codes got shows, which waits for the
// token to come back, and checks that it leaves the browser's cookies alone.
func shownCodesOf(t *testing.T, got awayAnswer) shownCodes {
	t.Helper()
	require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
	assert.Empty(t, got.header.Values("Set-Cookie"))
	var shown struct{ Data shownCodes }
	require.NoError(t, json.Unmarshal(got.body, &shown))
	require.NotEmpty(t, shown.Data.BackupCodes)
	require.NotEmpty(t, shown.Data.Token)
	return shown.Data
}

// assertNotLogged checks that api's log holds none of secrets.
func assertNotLogged(t *testing.T, api *servertest.Copy, secrets ...string) {
	t.Helper()
	logs := api.Logs()
	for _, secret := range secrets {
		require.NotEmpty(t, secret)
		assert.NotContains(t, logs, secret)
	}
}

// assertOnlyCounted checks that the account with id is as before, rows
// [accountRows] returned, but for attempts, of which it has counted more.
func assertOnlyCounted(t *testing.T, deployment *servertest.Deployment, id int64, before map[string]string, attempts savedAttempts, counted int) {
	t.Helper()
	after := accountRows(t, deployment.DB, id)
	assert.Equal(t, counted, rowCount(t, after[attempts.name])-rowCount(t, before[attempts.name]), "%s counted", attempts.name)
	if counted != 0 {
		after[attempts.name] = before[attempts.name]
	}
	assert.Equal(t, before, after)
}

// rowCount returns how many rows a table's JSON of [accountRows] holds.
func rowCount(t *testing.T, rows string) int {
	t.Helper()
	var list []json.RawMessage
	require.NoError(t, json.Unmarshal([]byte(rows), &list))
	return len(list)
}

// savedStep returns the last step user's authenticator had a code accepted
// for, or -1 for none.
func savedStep(t *testing.T, deployment *servertest.Deployment, user int64) int64 {
	t.Helper()
	var step int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT last_step FROM user_totp WHERE user_id = $1", user).Scan(&step))
	return step
}

// codeStep returns the step of the authenticator codes of at, 30 seconds
// each (RFC 6238, section 4.1).
func codeStep(at time.Time) int64 {
	return at.Unix() / 30
}

// wrongCode returns six digits that an authenticator with secret shows
// neither at the test clock's time nor a step earlier or later, which
// amplop takes too.
func wrongCode(t *testing.T, deployment *servertest.Deployment, secret string) string {
	t.Helper()
	shown := map[string]bool{}
	for _, skew := range []time.Duration{-30 * time.Second, 0, 30 * time.Second} {
		code, err := otptotp.GenerateCodeCustom(secret, deployment.Clock.Now().Add(skew),
			otptotp.ValidateOpts{Period: 30, Digits: otp.DigitsSix, Algorithm: otp.AlgorithmSHA1})
		require.NoError(t, err)
		shown[code] = true
	}
	for _, code := range []string{"000000", "000001", "000002"} {
		if !shown[code] {
			return code
		}
	}
	return "000003"
}

// Every operation that takes a code stops taking any, a right one included,
// once the account has sent too many wrong ones, for as long as the answer
// says.
func TestTOTPCodeThrottled(t *testing.T) {
	t.Parallel()
	// on turns two-factor on for client's account, and moves the clock past
	// the code that took.
	on := func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
		secret, _ := enrollTOTP(t, deployment, api, client, servertest.MemberPassword)
		deployment.Clock.Advance(time.Minute)
		return secret
	}
	for _, c := range []struct {
		name string
		// given brings the member's two-factor to where path takes a code, and
		// returns the authenticator's secret.
		given func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client) string
		path  string
	}{
		{"checking an enrollment's code", func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy, client *http.Client) string {
			return startEnrollment(t, api, client, servertest.MemberPassword)
		}, enrollmentCodePath},
		{"replacing the backup codes", on, replacementPath},
		{"turning off", on, disablePath},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			// Given a member who sent as many wrong codes as they may, ten
			// minutes ago.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: enrollmentTime})
			client, member := deployment.Member(t), memberID(t, deployment, servertest.MemberEmail)
			secret := c.given(t, deployment, api, client)
			saveCodeFailures(t, deployment, member, codeFailures, deployment.Clock.Now().Add(-10*time.Minute))
			before := accountRows(t, deployment.DB, member)
			code := deployment.AuthenticatorCode(t, secret)

			// When they send the right code.
			got := answerOf(t, client, totpRequest(t, api, c.path, "code", code))

			// Then it is refused and changes nothing, and the operator can see
			// whose codes are.
			assertProblem(t, codesThrottledProblem, got)
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
			logged := logLines(api.Logs(), `msg="TOTP code attempts throttled"`)
			require.Len(t, logged, 1)
			assert.Contains(t, logged[0], "level=WARN")
			assert.Contains(t, logged[0], "user_id="+strconv.FormatInt(member, 10)+" ")
			assert.Contains(t, logged[0], "request_id=")
			assertNotLogged(t, api, code, secret)

			// And once the wait it names is over, a right code is taken.
			deployment.Clock.Advance(retryAfter(t, got.header))
			status, body := sendRequest(t, client, totpRequest(t, api, c.path, "code", deployment.AuthenticatorCode(t, secret)))
			assert.Equal(t, http.StatusOK, status, "body: %s", body)
		})
	}
}

// Every wrong code of the last day counts, however far apart they were sent:
// at the daily limit even the right code is refused, until the oldest one is
// a day old.
func TestTOTPCodeDailyLimit(t *testing.T) {
	t.Parallel()
	// Given a member whose wrong codes of an hour ago fill the longer limit,
	// and none the shorter one.
	m := newTOTPMember(t)
	saveCodeFailures(t, m.deployment, m.id, dailyCodeFailures, m.deployment.Clock.Now().Add(-time.Hour))
	before := accountRows(t, m.deployment.DB, m.id)

	// When they send the right code.
	got := answerOf(t, m.client, totpRequest(t, m.api, replacementPath, "code", m.code(t)))

	// Then it is refused and changes nothing, until those are a day old.
	assertProblem(t, codesThrottledProblem, got)
	assert.Equal(t, before, accountRows(t, m.deployment.DB, m.id))
	wait := retryAfter(t, got.header)
	assert.Equal(t, 23*time.Hour, wait)
	m.deployment.Clock.Advance(wait)
	status, body := sendRequest(t, m.client, totpRequest(t, m.api, replacementPath, "code", m.code(t)))
	assert.Equal(t, http.StatusOK, status, "body: %s", body)
}
