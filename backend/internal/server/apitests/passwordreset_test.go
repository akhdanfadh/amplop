package apitests

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

const (
	resetPasswordPath       = "/reset-password"
	passwordResetLinksPath  = "/api/v0/password-reset/links"
	passwordResetRedeemPath = passwordResetLinksPath + "/redeem"
	resetLinksCleanup       = "amplop.cleanup.password-reset-links"
)

// The problem types of password reset's refusals.
const (
	resetThrottledType   = "/api/v0/problems/password-reset-throttled"
	resetLinkInvalidType = "/api/v0/problems/password-reset-link-invalid"
)

// chosenPassword is the password a member chooses with a reset link in
// these tests.
const chosenPassword = "the member's chosen password"

// resetLinkRow is a row of password_reset_links.
type resetLinkRow struct {
	TokenHash []byte
	UserID    int64
	Email     string
	CreatedAt time.Time
	ExpiresAt time.Time
}

// resetLinkRows returns every saved reset link, oldest first.
func resetLinkRows(t *testing.T, deployment *servertest.Deployment) []resetLinkRow {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT token_hash, user_id, email, created_at, expires_at FROM password_reset_links ORDER BY created_at, token_hash")
	require.NoError(t, err)
	links, err := pgx.CollectRows(rows, pgx.RowToStructByPos[resetLinkRow])
	require.NoError(t, err)
	for i := range links {
		links[i].CreatedAt, links[i].ExpiresAt = links[i].CreatedAt.UTC(), links[i].ExpiresAt.UTC()
	}
	return links
}

// resetAttemptRow is a row of password_reset_attempts without its ID.
type resetAttemptRow struct {
	Client    *string
	UserID    *int64
	LinkedAt  *time.Time
	CreatedAt time.Time
}

// resetAttemptRows returns every saved reset attempt, oldest first, by ID.
func resetAttemptRows(t *testing.T, deployment *servertest.Deployment) (ids []int64, attempts []resetAttemptRow) {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT id, client_prefix, user_id, linked_at, created_at FROM password_reset_attempts ORDER BY id")
	require.NoError(t, err)
	defer rows.Close()
	for rows.Next() {
		var id int64
		var attempt resetAttemptRow
		require.NoError(t, rows.Scan(&id, &attempt.Client, &attempt.UserID, &attempt.LinkedAt, &attempt.CreatedAt))
		attempt.CreatedAt = attempt.CreatedAt.UTC()
		if attempt.LinkedAt != nil {
			*attempt.LinkedAt = attempt.LinkedAt.UTC()
		}
		ids, attempts = append(ids, id), append(attempts, attempt)
	}
	require.NoError(t, rows.Err())
	return ids, attempts
}

// Statements that save $1 reset attempts made at $3.
const (
	// saveClientAttempts saves requests from the client $2.
	saveClientAttempts = "INSERT INTO password_reset_attempts (client_prefix, created_at) SELECT $2, $3 FROM generate_series(1, $1)"
	// saveLinkAttempts saves links counted for the account $2.
	saveLinkAttempts = "INSERT INTO password_reset_attempts (user_id, linked_at, created_at) SELECT $2, $3, $3 FROM generate_series(1, $1)"
)

// resetEvent is a password-reset audit event.
type resetEvent struct {
	Actor, Target *int64
	At            time.Time
}

// resetEvents returns the password-reset audit events, oldest first.
func resetEvents(t *testing.T, deployment *servertest.Deployment) []resetEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT actor_user_id, target_user_id, occurred_at FROM audit_events WHERE action = 'password-reset' ORDER BY id")
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[resetEvent])
	require.NoError(t, err)
	for i := range events {
		events[i].At = events[i].At.UTC()
	}
	return events
}

// savedInputs returns the saved input of each run of workflow, as DBOS's
// listing returns it, written as JSON.
func savedInputs(t *testing.T, deployment *servertest.Deployment, workflow string) []string {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(workflow), dbos.WithFilterLoadInput(true))
	require.NoError(t, err)
	inputs := make([]string, len(runs))
	for i, run := range runs {
		inputs[i] = jsonText(t, run.Input)
	}
	return inputs
}

// portableInput returns what [savedInputs] returns for a run saved as
// portable JSON whose one argument has fields.
func portableInput(t *testing.T, fields map[string]any) string {
	t.Helper()
	// The listing decodes the envelope into a map, whose keys jsonText sorts.
	var envelope map[string]any
	args := dbos.PortableWorkflowArgs{PositionalArgs: []any{fields}, NamedArgs: map[string]any{}}
	require.NoError(t, json.Unmarshal([]byte(jsonText(t, args)), &envelope))
	return jsonText(t, envelope)
}

// jsonText returns value as JSON.
func jsonText(t *testing.T, value any) string {
	t.Helper()
	raw, err := json.Marshal(value)
	require.NoError(t, err)
	return string(raw)
}

// resetRequest returns a visitor's request on api for a reset link to
// email.
func resetRequest(t *testing.T, api *servertest.Copy, email string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(passwordResetLinksPath).String(), jsonText(t, map[string]string{"email": email}))
}

// sendResetLink asks api for a reset link for the member, waits for the
// jobs, and returns the secret of the link mailServer received last.
func sendResetLink(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, mailServer *smtptest.Server) string {
	t.Helper()
	before := len(mailServer.Messages())
	askResetLink(t, deployment, api, servertest.MemberEmail)
	deployment.WaitForJobs(t)
	messages := mailServer.Messages()
	require.Len(t, messages, before+1)
	return linkSecret(t, messages[before], resetPasswordPath)
}

// resetCompletion returns a visitor's request on api that sets password
// with the reset link of secret, sent to email.
func resetCompletion(t *testing.T, api *servertest.Copy, secret, email, password string) *http.Request {
	t.Helper()
	body := jsonText(t, map[string]string{"secret": secret, "email": email, "password": password})
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath(passwordResetRedeemPath).String(), body)
}

// linkedDeployment returns a deployment with one copy that answers and runs
// jobs, its mail server, and the secret of a reset link the member got.
func linkedDeployment(t *testing.T) (*servertest.Deployment, *servertest.Copy, *smtptest.Server, string) {
	t.Helper()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	mailServer := useMailServer(t, api, deployment.Admin(t))
	return deployment, api, mailServer, sendResetLink(t, deployment, api, mailServer)
}

// Every email gets the same answer, and only an active account with that
// verified email gets a link, for an hour.
func TestPasswordResetRequest(t *testing.T) {
	t.Parallel()

	t.Run("who gets a link", func(t *testing.T) {
		t.Parallel()

		// Given the verified member, the unverified administrator, a verified
		// account that is deactivated, and no worker yet.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		mailServer := useMailServer(t, api, deployment.Admin(t))
		member, admin := memberID(t, deployment, servertest.MemberEmail), adminID(t, deployment)
		const deactivatedEmail, unknownEmail = "left@example.org", "kate@example.org"
		deactivated := insertUser(t, deployment, deactivatedEmail, "member")
		_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = $2, deactivated_at = $2 WHERE id = $1", deactivated, deployment.Clock.Now())
		require.NoError(t, err)
		deployment.Clock.Advance(30 * time.Minute)
		askedAt := deployment.Clock.Now()

		// When a link is asked for each and for an unknown email, and a
		// worker runs the jobs a minute later.
		var answers []awayAnswer
		for _, email := range []string{"Member@Example.com", unknownEmail, servertest.AdminEmail, deactivatedEmail} {
			answers = append(answers, answerOf(t, deployment.Client, resetRequest(t, api, email)))
		}
		deployment.Clock.Advance(time.Minute)
		sentAt := deployment.Clock.Now()
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		deployment.WaitForJobs(t)

		// Then every answer is the same, its headers too, apart from those
		// that name the request.
		for _, got := range answers {
			got.header.Del("Date")
			got.header.Del("X-Request-ID")
			assert.Equal(t, answers[0].header, got.header)
			assert.Equal(t, http.StatusAccepted, got.status, "body: %s", got.body)
			assert.JSONEq(t, requestedBody, string(got.body))
			assert.Empty(t, got.header.Values("Set-Cookie"))
		}

		// The member alone gets a link, at the account's own address.
		messages := mailServer.Messages()
		require.Equal(t, []string{servertest.MemberEmail}, recipients(messages))
		assert.Equal(t, "Reset your amplop password", messageSubject(t, messages[0]))
		secret := linkSecret(t, messages[0], resetPasswordPath)
		assert.Equal(t, "Someone asked to reset the password of your amplop account at "+servertest.PublicURL+".\r\n\r\n"+
			"To choose a new password, open this link:\r\n\r\n"+
			servertest.PublicURL+"/reset-password#secret="+secret+"\r\n\r\n"+
			"The link expires in 1 hour. If you didn't ask for this, you can ignore this email. Your password stays the same unless the link is used.\r\n", messageText(t, messages[0]))

		// The table holds the secret's hash alone, and the log no secret.
		raw, err := base64.RawURLEncoding.Strict().DecodeString(secret)
		require.NoError(t, err)
		hash := sha256.Sum256(raw)
		assert.Equal(t, []resetLinkRow{{hash[:], member, servertest.MemberEmail, sentAt, sentAt.Add(time.Hour)}}, resetLinkRows(t, deployment))
		assert.NotContains(t, deployment.Logs(), secret)

		// Each request counts for its client, and the sent link for the
		// member.
		ids, attempts := resetAttemptRows(t, deployment)
		client := visitorClient
		assert.Equal(t, []resetAttemptRow{
			{Client: &client, UserID: &member, LinkedAt: &sentAt, CreatedAt: askedAt},
			{Client: &client, CreatedAt: askedAt},
			{Client: &client, CreatedAt: askedAt},
			{Client: &client, CreatedAt: askedAt},
		}, attempts)

		// The saved jobs hold IDs alone, 0 for no account, and no email.
		require.Len(t, ids, 4)
		var want []string
		for i, user := range []int64{member, 0, admin, deactivated} {
			want = append(want, portableInput(t, map[string]any{"AttemptID": ids[i], "UserID": user}))
		}
		assert.ElementsMatch(t, want, savedInputs(t, deployment, resetLinkWorkflow))
	})

	t.Run("earlier link", func(t *testing.T) {
		t.Parallel()

		// Given a link the member got.
		deployment, api, mailServer, earlier := linkedDeployment(t)

		// When they ask for another.
		later := sendResetLink(t, deployment, api, mailServer)

		// Then it is a new one, and the earlier still completes a reset.
		assert.NotEqual(t, earlier, later)
		status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, earlier, servertest.MemberEmail, chosenPassword))
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
		deployment.WaitForJobs(t)
	})
}

// A request with an invalid email, and one from a client that asked too
// often, are refused with their reason, and save nothing.
func TestPasswordResetRequestRefused(t *testing.T) {
	t.Parallel()

	t.Run("invalid email", func(t *testing.T) {
		t.Parallel()

		// Given an API.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})

		// When a link is asked for an email with a zero-width space, which the
		// contract's format lets through.
		status, body := sendRequest(t, deployment.Client, resetRequest(t, api, "member\u200b@example.com"))

		// Then the answer names the field, and no attempt is saved.
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
		problemType, location := problemOf(t, body)
		assert.Equal(t, validationType, problemType)
		assert.Equal(t, "body.email", location)
		assert.Zero(t, countRows(t, deployment, "password_reset_attempts"))
	})

	// One client may ask 10 times in 15 minutes, as the operation's
	// description says.
	for _, c := range []struct {
		name       string
		n          int
		client     string
		age        time.Duration
		retryAfter string // "" for an accepted request
	}{
		{"10 in 15 minutes are the limit", 10, visitorClient, 5 * time.Minute, "600"},
		{"9 in 15 minutes leave room", 9, visitorClient, 5 * time.Minute, ""},
		{"10 are forgotten after 15 minutes", 10, visitorClient, 15 * time.Minute, ""},
		{"10 of another client count for it alone", 10, otherClient, 5 * time.Minute, ""},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given requests a client made before.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			_, err := deployment.DB.Exec(t.Context(), saveClientAttempts, c.n, c.client, deployment.Clock.Now().Add(-c.age))
			require.NoError(t, err)

			// When this client asks once more.
			got := answerOf(t, deployment.Client, resetRequest(t, api, "kate@example.org"))

			// Then it is accepted and counted, or told how long to wait, with
			// no attempt and no job saved.
			jobs := len(savedInputs(t, deployment, resetLinkWorkflow))
			if c.retryAfter == "" {
				require.Equal(t, http.StatusAccepted, got.status, "body: %s", got.body)
				assert.Equal(t, c.n+1, countRows(t, deployment, "password_reset_attempts"))
				assert.Equal(t, 1, jobs)
				return
			}
			require.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
			problemType, _ := problemOf(t, got.body)
			assert.Equal(t, resetThrottledType, problemType)
			assert.Equal(t, c.retryAfter, got.header.Get("Retry-After"))
			assert.Equal(t, c.n, countRows(t, deployment, "password_reset_attempts"))
			assert.Zero(t, jobs)
		})
	}
}

// An account past its limits gets no link, and the answer does not tell.
// The operation's description gives the limits: 3 links in an hour and 5 in
// 24 hours.
func TestPasswordResetLinkLimits(t *testing.T) {
	t.Parallel()
	for _, c := range []struct {
		name  string
		n     int
		age   time.Duration
		other bool // the links are the administrator's, not the member's
		sends bool
	}{
		{name: "3 in the hour are the limit", n: 3, age: 59 * time.Minute},
		{name: "2 in the hour leave room", n: 2, age: 59 * time.Minute, sends: true},
		{name: "3 are forgotten after an hour", n: 3, age: time.Hour, sends: true},
		{name: "5 in the day are the limit", n: 5, age: 23 * time.Hour},
		{name: "4 in the day leave room", n: 4, age: 23 * time.Hour, sends: true},
		{name: "5 are forgotten after a day", n: 5, age: 24 * time.Hour, sends: true},
		{name: "5 of another account count for it alone", n: 5, age: time.Minute, other: true, sends: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given links sent to an account before.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			account := memberID(t, deployment, servertest.MemberEmail)
			if c.other {
				account = adminID(t, deployment)
			}
			_, err := deployment.DB.Exec(t.Context(), saveLinkAttempts, c.n, account, deployment.Clock.Now().Add(-c.age))
			require.NoError(t, err)

			// When the member asks for one.
			status, body := sendRequest(t, deployment.Client, resetRequest(t, api, servertest.MemberEmail))
			deployment.WaitForJobs(t)

			// Then the answer is the usual one, and a link is saved and sent
			// only under the limits.
			require.Equal(t, http.StatusAccepted, status, "body: %s", body)
			assert.JSONEq(t, requestedBody, string(body))
			want := 0
			if c.sends {
				want = 1
			}
			assert.Len(t, mailServer.Messages(), want)
			assert.Len(t, resetLinkRows(t, deployment), want)
		})
	}
}

// A reset link sets its account's password, and ends the account's sign-ins
// and what was in progress in two-factor.
func TestPasswordResetCompletion(t *testing.T) {
	t.Parallel()

	t.Run("signed out everywhere", func(t *testing.T) {
		t.Parallel()

		// Given a member with two-factor authentication and new backup codes
		// not saved yet, a session, an unfinished sign-in, as many wrong
		// passwords as one client may send for an email, and two reset links.
		deployment, api, mailServer, earlier := linkedDeployment(t)
		secret := sendResetLink(t, deployment, api, mailServer)
		saveSignInRows(t, deployment)
		member, admin := memberID(t, deployment, servertest.MemberEmail), adminID(t, deployment)
		visitor := servertest.NewClient(t)
		for range pairFailures {
			status, body := postSignIn(t, api, visitor, servertest.MemberEmail, "a wrong password")
			require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
		}
		status, body := postSignIn(t, api, visitor, servertest.MemberEmail, "a wrong password")
		require.Equal(t, http.StatusTooManyRequests, status, "body: %s", body)
		before, others := accountRows(t, deployment.DB, member), accountRows(t, deployment.DB, admin)
		for _, table := range []string{"sessions", "sign_in_challenges", "sign_in_attempts", "password_reset_links", "user_totp", "totp_backup_codes", "totp_waiting_backup_codes"} {
			require.NotEqual(t, noRows, before[table], table)
		}
		deployment.Clock.Advance(time.Minute)
		at := deployment.Clock.Now()

		// When they choose a new password with the later link.
		got := answerOf(t, visitor, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
		deployment.WaitForJobs(t)

		// Then the answer names the account and signs no one in.
		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.JSONEq(t, `{"data":{"email":"`+servertest.MemberEmail+`"}}`, string(got.body))
		assert.Empty(t, got.header.Values("Set-Cookie"))

		// Sessions, sign-ins under way, counted failures, reset links and
		// backup codes waiting to be saved are gone; two-factor authentication
		// and other accounts stay.
		after := accountRows(t, deployment.DB, member)
		for _, table := range []string{"sessions", "sign_in_challenges", "sign_in_attempts", "password_reset_links", "totp_waiting_backup_codes"} {
			assert.Equal(t, noRows, after[table], table)
		}
		for _, table := range []string{"user_totp", "totp_backup_codes", "email_verification_links"} {
			assert.Equal(t, before[table], after[table], table)
		}
		assert.Equal(t, others, accountRows(t, deployment.DB, admin))
		status, body = sendRequest(t, visitor, resetCompletion(t, api, earlier, servertest.MemberEmail, "another password 5f1e"))
		assert.Equal(t, http.StatusNotFound, status, "body: %s", body)

		// The new password signs in, up to the code, and the old one does
		// not.
		status, body = postSignIn(t, api, visitor, servertest.MemberEmail, chosenPassword)
		assert.Equal(t, http.StatusCreated, status, "body: %s", body)
		assert.JSONEq(t, signInCodeBody, string(body))
		status, body = postSignIn(t, api, visitor, servertest.MemberEmail, servertest.MemberPassword)
		assert.Equal(t, http.StatusUnauthorized, status, "body: %s", body)

		// One event names the account and no actor, the owner is told, and
		// the job that told them holds no email.
		assert.Equal(t, []resetEvent{{nil, &member, at}}, resetEvents(t, deployment))
		messages := mailServer.Messages()
		require.Len(t, messages, 3)
		assert.Equal(t, servertest.MemberEmail, messages[2].To)
		assert.Equal(t, "Your amplop password was changed", messageSubject(t, messages[2]))
		assert.Equal(t, []string{portableInput(t, map[string]any{"UserID": member, "ChangedAt": at})}, savedInputs(t, deployment, changedNoticeWorkflow))
	})

	for name, c := range map[string]struct {
		checked bool          // whether the setup's code was checked, so its backup codes wait
		age     time.Duration // how long before the reset the setup started
		status  string        // what the member reads after it
	}{
		"two-factor setup without a checked code ends": {false, time.Minute, "off"},
		"two-factor setup with a checked code ends":    {true, time.Minute, "off"},
		"expired two-factor setup stays":               {true, 20 * time.Minute, "expired"},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			// Given a reset link, and a member who left a two-factor setup, before
			// or after its code was checked.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All, RequestTimeout: enrollmentTime})
			link := sendResetLink(t, deployment, api, useMailServer(t, api, deployment.Admin(t)))
			member := deployment.Member(t)
			earlier := startEnrollment(t, api, member, servertest.MemberPassword)
			if c.checked {
				checkEnrollmentCode(t, deployment, api, member, earlier)
			}
			deployment.Clock.Advance(c.age)

			// When the link is used.
			status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, link, servertest.MemberEmail, chosenPassword))
			deployment.WaitForJobs(t)

			// Then no codes wait, the status is c's, also once the setup's own
			// time has passed, and the next setup is a new one.
			require.Equal(t, http.StatusOK, status, "body: %s", body)
			assert.Zero(t, rowsOf(t, deployment, "totp_waiting_backup_codes", memberID(t, deployment, servertest.MemberEmail)))
			status, body = sendRequest(t, member, signInRequest(t, api, servertest.MemberEmail, chosenPassword))
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			assertTOTPStatus(t, api, member, totpStatusBody(c.status, 0, false))
			deployment.Clock.Advance(enrollmentLifetime)
			assertTOTPStatus(t, api, member, totpStatusBody(c.status, 0, false))
			status, body = sendJSON(t, member, http.MethodPost, api.URL.JoinPath(waitingCodesPath).String(), `{"password":"`+chosenPassword+`"}`)
			assert.Equal(t, http.StatusConflict, status, "body: %s", body)
			assert.NotEqual(t, earlier, startEnrollment(t, api, member, chosenPassword))
		})
	}

	t.Run("email in another spelling", func(t *testing.T) {
		t.Parallel()

		// Given a reset link.
		deployment, api, _, secret := linkedDeployment(t)

		// When its email is typed in another case, with spaces around it.
		status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, " \tMEMBER@Example.COM\t", chosenPassword))
		deployment.WaitForJobs(t)

		// Then the link completes, and the answer has the account's own
		// spelling.
		require.Equal(t, http.StatusOK, status, "body: %s", body)
		assert.JSONEq(t, `{"data":{"email":"`+servertest.MemberEmail+`"}}`, string(body))
	})

	t.Run("just before expiry", func(t *testing.T) {
		t.Parallel()

		// Given a reset link in its last microsecond.
		deployment, api, _, secret := linkedDeployment(t)
		deployment.Clock.Advance(time.Hour - time.Microsecond)

		// When it is used.
		status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
		deployment.WaitForJobs(t)

		// Then it completes.
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
	})
}

// A refused completion answers its reason and leaves the account, its
// password and its links as they were. The copy has too little memory for
// any password hash, so a refusal that came after one would answer 503.
func TestPasswordResetCompletionRefused(t *testing.T) {
	t.Parallel()
	const (
		invalidEmail    = "Enter an email address, like name@example.com."
		invalidPassword = "Use 15 to 128 characters."
	)
	// unknownSecret is well formed, and no link has it.
	unknownSecret := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("u", 32)))
	deactivate := "UPDATE users SET deactivated_at = now() WHERE id = $1"
	changeEmail := "UPDATE users SET email = 'new@example.com' WHERE id = $1"
	for _, c := range []struct {
		name     string
		change   string // SQL run on the account once the link is sent
		after    time.Duration
		secret   string // "" sends the link's
		email    string // "" types the link's
		password string // "" chooses chosenPassword
		// The input error of a 422; none means the 404 of a link that is
		// not valid.
		location, message string
	}{
		{name: "malformed secret", secret: "not-a-secret"},
		{name: "unknown secret", secret: unknownSecret},
		{name: "expired link", after: time.Hour},
		{name: "expired link, another email", after: time.Hour, email: servertest.AdminEmail},
		{name: "deactivated account", change: deactivate},
		{name: "deactivated account, another email", change: deactivate, email: servertest.AdminEmail},
		{name: "account's email changed", change: changeEmail},
		{name: "account's email changed, the new one typed", change: changeEmail, email: "new@example.com"},
		{name: "another email", email: servertest.AdminEmail, location: "body.email", message: linkEmailMessage},
		{name: "hidden character in the email", email: "member\u200b@example.com", location: "body.email", message: invalidEmail},
		{name: "short password", password: "too short", location: "body.password", message: invalidPassword},
		{name: "long password", password: strings.Repeat("p", 129), location: "body.password", message: invalidPassword},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a reset link the member got, and what happened since.
			deployment, _, _, secret := linkedDeployment(t)
			api := deployment.StartCopy(t, servertest.CopyOptions{HashMemory: 1})
			member := memberID(t, deployment, servertest.MemberEmail)
			if c.change != "" {
				_, err := deployment.DB.Exec(t.Context(), c.change, member)
				require.NoError(t, err)
			}
			deployment.Clock.Advance(c.after)
			before := accountRows(t, deployment.DB, member)
			if c.secret != "" {
				secret = c.secret
			}
			email, password := servertest.MemberEmail, chosenPassword
			if c.email != "" {
				email = c.email
			}
			if c.password != "" {
				password = c.password
			}

			// When a completion is sent.
			status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, email, password))

			// Then it is refused, repeating no input, and nothing changed.
			problemType, location := problemOf(t, body)
			if c.location == "" {
				require.Equal(t, http.StatusNotFound, status, "body: %s", body)
				assert.Equal(t, resetLinkInvalidType, problemType)
			} else {
				require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
				assert.Equal(t, validationType, problemType)
				assert.Equal(t, c.location, location)
				assert.Equal(t, c.message, inputMessageOf(t, body))
			}
			for _, input := range []string{secret, email, password} {
				assert.NotContains(t, string(body), input, "the answer repeats an input")
			}
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
			assert.Empty(t, resetEvents(t, deployment))
			assert.Empty(t, savedInputs(t, deployment, changedNoticeWorkflow))
		})
	}

	t.Run("then its own email", func(t *testing.T) {
		t.Parallel()

		// Given a reset link refused once for another email.
		deployment, api, _, secret := linkedDeployment(t)
		status, body := sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.AdminEmail, chosenPassword))
		require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)

		// When its own email is typed.
		status, body = sendRequest(t, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword))
		deployment.WaitForJobs(t)

		// Then it completes.
		assert.Equal(t, http.StatusOK, status, "body: %s", body)
	})
}

// lockResetClient takes the lock that keeps the requests for a reset link
// of the client $1 one after another.
const lockResetClient = "SELECT pg_advisory_xact_lock(hashtextextended('amplop.password-reset:' || $1::text, 0))"

// A request, a link job and a completion each decide only once they hold
// their lock, by what another transaction committed while they waited.
func TestPasswordResetWaits(t *testing.T) {
	t.Parallel()

	t.Run("requests counted meanwhile", func(t *testing.T) {
		t.Parallel()

		// Given a transaction that holds the client's lock.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		holder := takeLocks(t, deployment, lockResetClient, visitorClient)

		// When the client's request waits for it while the transaction saves
		// the client's 10 requests.
		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, deployment.Client, resetRequest(t, api, "kate@example.org")),
			"the request did not wait for the client's lock")
		_, err := holder.Exec(t.Context(), saveClientAttempts, 10, visitorClient, deployment.Clock.Now())
		require.NoError(t, err)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

		// Then the request counts them.
		assert.Equal(t, http.StatusTooManyRequests, got.status, "body: %s", got.body)
		assert.Equal(t, 10, countRows(t, deployment, "password_reset_attempts"))
	})

	// A request counts from when it holds the client's lock, not from when it
	// arrived.
	t.Run("request dated by its lock", func(t *testing.T) {
		t.Parallel()

		// Given a transaction that holds the client's lock.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		holder := takeLocks(t, deployment, lockResetClient, visitorClient)

		// When the client's request waits for it for a minute.
		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, deployment.Client, resetRequest(t, api, "kate@example.org")),
			"the request did not wait for the client's lock")
		deployment.Clock.Advance(time.Minute)
		at := deployment.Clock.Now()
		require.NoError(t, holder.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the request did not end"))

		// Then its attempt has the later time.
		require.Equal(t, http.StatusAccepted, got.status, "body: %s", got.body)
		_, attempts := resetAttemptRows(t, deployment)
		require.Len(t, attempts, 1)
		assert.Equal(t, at, attempts[0].CreatedAt)
	})

	// A link's hour starts when its job holds the account, not when the job
	// started.
	t.Run("link dated by its lock", func(t *testing.T) {
		t.Parallel()

		// Given a transaction that holds the member's row.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		useMailServer(t, api, deployment.Admin(t))
		holder := takeLocks(t, deployment, lockAccount, memberID(t, deployment, servertest.MemberEmail))

		// When the member's link job waits for it for a minute.
		askResetLink(t, deployment, api, servertest.MemberEmail)
		postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the link job did not wait for the member's row")
		deployment.Clock.Advance(time.Minute)
		at := deployment.Clock.Now()
		require.NoError(t, holder.Rollback(t.Context()))
		deployment.WaitForJobs(t)

		// Then the link has the later time, and an hour from it.
		links := resetLinkRows(t, deployment)
		require.Len(t, links, 1)
		assert.Equal(t, at, links[0].CreatedAt)
		assert.Equal(t, at.Add(time.Hour), links[0].ExpiresAt)
	})

	// The link job waits for the account's row in either case: without its
	// own lock it would wait only once it saves the link, after it decided.
	for _, c := range []struct {
		name      string
		meanwhile func(t *testing.T, deployment *servertest.Deployment, holder pgx.Tx, member int64)
	}{
		{"links counted meanwhile", func(t *testing.T, deployment *servertest.Deployment, holder pgx.Tx, member int64) {
			t.Helper()
			_, err := holder.Exec(t.Context(), saveLinkAttempts, 3, member, deployment.Clock.Now())
			require.NoError(t, err)
		}},
		{"deactivated before the link", func(t *testing.T, deployment *servertest.Deployment, holder pgx.Tx, member int64) {
			t.Helper()
			_, err := holder.Exec(t.Context(), "UPDATE users SET deactivated_at = $2 WHERE id = $1", member, deployment.Clock.Now())
			require.NoError(t, err)
		}},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a transaction that holds the member's row.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			member := memberID(t, deployment, servertest.MemberEmail)
			holder := takeLocks(t, deployment, lockAccount, member)

			// When the member's link job waits for it while the transaction
			// changes what the job decides by.
			askResetLink(t, deployment, api, servertest.MemberEmail)
			postgrestest.WaitForLockBy(t, deployment.DB, "amplop worker worker", "the link job did not wait for the member's row")
			c.meanwhile(t, deployment, holder, member)
			require.NoError(t, holder.Commit(t.Context()))
			deployment.WaitForJobs(t)

			// Then no link is saved or sent.
			assert.Empty(t, resetLinkRows(t, deployment))
			assert.Empty(t, mailServer.Messages())
		})
	}

	// Of two completions with one link, the second finds it used. The first
	// dates the change by the time it holds the row, not by its start.
	t.Run("same link twice", func(t *testing.T) {
		t.Parallel()

		// Given a reset link, and a transaction that holds the member's row.
		deployment, api, mailServer, secret := linkedDeployment(t)
		member := memberID(t, deployment, servertest.MemberEmail)
		holder := takeLocks(t, deployment, lockAccount, member)

		// When two completions wait for the row for a minute.
		got := make([]awayAnswer, 2)
		var sent []<-chan error
		for i := range got {
			sent = append(sent, postgrestest.Blocked(t, deployment.DB,
				sendInto(&got[i], deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword)),
				"completion %d did not wait for the member's row", i))
		}
		deployment.Clock.Advance(time.Minute)
		at := deployment.Clock.Now()
		require.NoError(t, holder.Rollback(t.Context()))
		for _, done := range sent {
			require.NoError(t, postgrestest.Receive(t, done, "a completion did not end"))
		}
		deployment.WaitForJobs(t)

		// Then one resets the password, at the later time, and the other is
		// refused.
		assert.ElementsMatch(t, []int{http.StatusOK, http.StatusNotFound}, []int{got[0].status, got[1].status})
		assert.Equal(t, []resetEvent{{nil, &member, at}}, resetEvents(t, deployment))
		messages := mailServer.Messages()
		require.Len(t, messages, 2)
		assert.Contains(t, messageText(t, messages[1]), "was changed on "+at.Format("2 January 2006 at 15:04 UTC"))
	})

	for _, c := range []struct {
		name  string
		sql   string // what the transaction does to the member $1 meanwhile
		after time.Duration
	}{
		{name: "deactivated meanwhile", sql: "UPDATE users SET deactivated_at = now() WHERE id = $1"},
		{name: "expired meanwhile", sql: lockAccount, after: time.Hour},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			// Given a reset link, and a transaction that holds the member's
			// row.
			deployment, api, _, secret := linkedDeployment(t)
			member := memberID(t, deployment, servertest.MemberEmail)
			holder := takeLocks(t, deployment, lockAccount, member)

			// When the link stops being valid while its completion waits.
			var got awayAnswer
			sent := postgrestest.Blocked(t, deployment.DB,
				sendInto(&got, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword)),
				"the completion did not wait for the member's row")
			_, err := holder.Exec(t.Context(), c.sql, member)
			require.NoError(t, err)
			deployment.Clock.Advance(c.after)
			require.NoError(t, holder.Commit(t.Context()))
			require.NoError(t, postgrestest.Receive(t, sent, "the completion did not end"))

			// Then it is refused.
			require.Equal(t, http.StatusNotFound, got.status, "body: %s", got.body)
			assert.Empty(t, resetEvents(t, deployment))
			assert.Len(t, resetLinkRows(t, deployment), 1)
		})
	}

	t.Run("lock order", func(t *testing.T) {
		t.Parallel()

		// Given a completion that waits for the member's row.
		deployment, api, _, secret := linkedDeployment(t)
		member := memberID(t, deployment, servertest.MemberEmail)
		holder := takeLocks(t, deployment, lockAccount, member)
		var got awayAnswer
		sent := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, deployment.Client, resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword)),
			"the completion did not wait for the member's row")

		// When another transaction takes the link's row.
		_, err := deployment.DB.Exec(t.Context(), "SELECT 1 FROM password_reset_links WHERE user_id = $1 FOR UPDATE NOWAIT", member)

		// Then it gets it: the completion locks the account's row first.
		assert.NoError(t, err, "the waiting completion already holds the link's row")
		require.NoError(t, holder.Rollback(t.Context()))
		require.NoError(t, postgrestest.Receive(t, sent, "the completion did not end"))
		assert.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		deployment.WaitForJobs(t)
	})
}

// A write refused at its last statement or at commit, by a trigger in the
// test's own database, leaves everything as it was.
func TestPasswordResetRollsBack(t *testing.T) {
	t.Parallel()
	const refuse = `CREATE FUNCTION public.refuse_write() RETURNS trigger LANGUAGE plpgsql AS
		$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`

	// A request's and a completion's last write saves their job.
	for _, c := range []struct{ name, trigger string }{
		{"job not saved", "CREATE TRIGGER refuse_write BEFORE INSERT ON dbos.workflow_status FOR EACH ROW EXECUTE FUNCTION public.refuse_write()"},
		{"commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER INSERT ON dbos.workflow_status DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.refuse_write()"},
	} {
		t.Run("request: "+c.name, func(t *testing.T) {
			t.Parallel()

			// Given a database that refuses the request's last write.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			// When a link is asked for.
			request := servertest.ExpectStatus(resetRequest(t, api, servertest.MemberEmail), http.StatusInternalServerError)
			status, body := sendRequest(t, deployment.Client, request)

			// Then the answer hides the cause, and no attempt and no job is
			// saved.
			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused")
			assert.Zero(t, countRows(t, deployment, "password_reset_attempts"))
			assert.Empty(t, savedInputs(t, deployment, resetLinkWorkflow))
		})

		t.Run("completion: "+c.name, func(t *testing.T) {
			t.Parallel()

			// Given a reset link, and a database that refuses the
			// completion's last write.
			deployment, api, mailServer, secret := linkedDeployment(t)
			member := memberID(t, deployment, servertest.MemberEmail)
			before := accountRows(t, deployment.DB, member)
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			// When the link is used.
			request := servertest.ExpectStatus(resetCompletion(t, api, secret, servertest.MemberEmail, chosenPassword), http.StatusInternalServerError)
			status, body := sendRequest(t, deployment.Client, request)

			// Then the answer hides the cause, the account is as it was, and
			// no event and no notice is saved.
			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused")
			assert.Equal(t, before, accountRows(t, deployment.DB, member))
			assert.Empty(t, resetEvents(t, deployment))
			assert.Empty(t, savedInputs(t, deployment, changedNoticeWorkflow))
			assert.Len(t, mailServer.Messages(), 1)
		})
	}

	// A link's last write counts it on the request's attempt.
	for _, c := range []struct{ name, trigger string }{
		{"link not counted", "CREATE TRIGGER refuse_write BEFORE UPDATE ON password_reset_attempts FOR EACH ROW EXECUTE FUNCTION public.refuse_write()"},
		{"commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER UPDATE ON password_reset_attempts DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION public.refuse_write()"},
	} {
		t.Run("link: "+c.name, func(t *testing.T) {
			t.Parallel()

			// Given a database that refuses the link job's last write.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
			mailServer := useMailServer(t, api, deployment.Admin(t))
			_, err := deployment.DB.Exec(t.Context(), refuse+c.trigger)
			require.NoError(t, err)

			// When the member asks for a link, and its job gives up.
			askResetLink(t, deployment, api, servertest.MemberEmail)
			deployment.WaitForJobs(t, resetLinkWorkflow)

			// Then no link is saved, and none is sent: a link is sent only
			// once it is saved for good.
			require.Equal(t, dbos.WorkflowStatusError, runStatus(t, deployment, resetLinkWorkflow).Status)
			assert.Empty(t, resetLinkRows(t, deployment))
			assert.Empty(t, mailServer.Messages())
		})
	}
}

// The worker's cleanups delete rows an hour past their use, through more
// than one batch, and keep the rest.
func TestPasswordResetCleanup(t *testing.T) {
	t.Parallel()

	t.Run("links", func(t *testing.T) {
		t.Parallel()

		// Given more links that expired an hour ago than one batch deletes,
		// one that expired 59 minutes ago, and a live one.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
		member, now := memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now()
		_, err := deployment.DB.Exec(t.Context(), `INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at)
			SELECT sha256(n::text::bytea), $1, $2, $3::timestamptz - interval '2 hours', $3::timestamptz - interval '1 hour'
			FROM generate_series(1, 1001) AS n`, member, servertest.MemberEmail, now)
		require.NoError(t, err)
		_, err = deployment.DB.Exec(t.Context(), `INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at)
			VALUES ('\x01', $1, $2, $3::timestamptz - interval '119 minutes', $3::timestamptz - interval '59 minutes'),
				('\x02', $1, $2, $3, $3::timestamptz + interval '1 hour')`, member, servertest.MemberEmail, now)
		require.NoError(t, err)

		// When the links' cleanup runs.
		_, err = dbos.TriggerSchedule[any](deployment.Jobs(t), resetLinksCleanup)
		require.NoError(t, err)
		deployment.WaitForJobs(t)

		// Then the last two are left.
		links := resetLinkRows(t, deployment)
		require.Len(t, links, 2)
		assert.Equal(t, [][]byte{{1}, {2}}, [][]byte{links[0].TokenHash, links[1].TokenHash})
	})

	// An attempt is kept for a day and an hour after its request and after
	// its link, whichever is later.
	t.Run("attempts", func(t *testing.T) {
		t.Parallel()

		// Given more attempts a day and an hour old than one batch deletes,
		// one a minute younger, and one whose link came a minute later.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
		member, client := memberID(t, deployment, servertest.MemberEmail), visitorClient
		old := deployment.Clock.Now().Add(-25 * time.Hour)
		later := old.Add(time.Minute)
		for _, attempt := range []struct {
			n       int
			created time.Time
			linked  *time.Time
		}{{1000, old, nil}, {1, old, &old}, {1, later, nil}, {1, old, &later}} {
			_, err := deployment.DB.Exec(t.Context(), `INSERT INTO password_reset_attempts (client_prefix, user_id, linked_at, created_at)
				SELECT $2, CASE WHEN $4::timestamptz IS NULL THEN NULL ELSE $3::bigint END, $4, $5 FROM generate_series(1, $1)`,
				attempt.n, client, member, attempt.linked, attempt.created)
			require.NoError(t, err)
		}

		// When the attempts' cleanup runs.
		_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), resetAttemptsCleanup)
		require.NoError(t, err)
		deployment.WaitForJobs(t)

		// Then the last two are left.
		_, attempts := resetAttemptRows(t, deployment)
		assert.Equal(t, []resetAttemptRow{
			{Client: &client, CreatedAt: later},
			{Client: &client, UserID: &member, LinkedAt: &later, CreatedAt: old},
		}, attempts)
	})
}
