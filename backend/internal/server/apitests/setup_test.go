package apitests

import (
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// The setup token and the first administrator's credentials in these
// tests.
const (
	setupToken    = "a-setup-token-of-at-least-32-characters"
	setupEmail    = "first@example.com"
	setupPassword = "the first administrator's password"
)

// Cookie names: a session's, and the unfinished sign-in's, which setup
// clears.
const (
	sessionCookieName   = "__Host-amplop-session"
	challengeCookieName = "__Host-amplop-challenge"
)

// The answers to compare a setup with.
const (
	setupDoneType         = "/api/v0/problems/setup-done"
	setupUnconfiguredType = "/api/v0/problems/setup-unconfigured"
	setupTokenInvalidType = "/api/v0/problems/setup-token-invalid"
)

// withSetupToken starts copies with [setupToken] configured.
var withSetupToken = servertest.CopyOptions{Settings: map[string]string{"AMPLOP_SETUP_TOKEN": setupToken}}

// Setup is unconfigured without a token and open with one, and done once
// an administrator exists, whether or not a token is configured; a member
// alone does not finish it.
func TestSetupStatus(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	open := deployment.StartCopy(t, withSetupToken)
	unconfigured := deployment.StartCopy(t, servertest.CopyOptions{})

	assert.Equal(t, "open", setupStatus(t, deployment, open))
	assert.Equal(t, "unconfigured", setupStatus(t, deployment, unconfigured))

	insertUser(t, deployment, "member@example.com", "member")
	assert.Equal(t, "open", setupStatus(t, deployment, open), "a member does not finish setup")
	assert.Equal(t, "unconfigured", setupStatus(t, deployment, unconfigured), "a member does not finish setup")

	insertUser(t, deployment, "admin@example.com", "admin")
	assert.Equal(t, "done", setupStatus(t, deployment, open))
	assert.Equal(t, "done", setupStatus(t, deployment, unconfigured))
}

// Setup saves the administrator, at the deployment's time, and signs them
// in on a session that can only set up two-factor authentication, which
// lasts from the deployment's time. The password then signs in. Neither
// the token nor the password reaches the log.
func TestSetupFirstAdmin(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	api := deployment.StartCopy(t, withSetupToken)
	client := servertest.NewClient(t)
	// The clock moves away from the real time, so a session counted from
	// the real time would show.
	deployment.Clock.Advance(time.Hour)
	// Someone tried to sign in from this client before there was an account.
	saveSignInFailures(t, deployment, "someone@example.org", visitorClient, 1, deployment.Clock.Now())
	const userAgent = "the setup browser"

	request := setupRequest(t, api, setupToken, "First@Example.COM", setupPassword)
	request.Header.Set("User-Agent", userAgent)
	resp, err := client.Do(request)
	require.NoError(t, err)
	var created struct {
		Data struct {
			ID    int64
			Email string
		}
	}
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&created))
	got := readAnswer(t, resp)

	require.Equal(t, http.StatusCreated, got.StatusCode)
	assert.Equal(t, setupEmail, created.Data.Email)
	var role string
	var createdAt time.Time
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT role, created_at FROM users WHERE id = $1 AND email = $2", created.Data.ID, setupEmail).Scan(&role, &createdAt))
	assert.Equal(t, "admin", role)
	assert.Equal(t, deployment.Clock.Now().UTC(), createdAt.UTC())
	cookies := map[string]*http.Cookie{}
	for _, cookie := range got.Cookies() {
		cookies[cookie.Name] = cookie
	}
	require.Contains(t, cookies, sessionCookieName)
	assert.Equal(t, int((15 * time.Minute).Seconds()), cookies[sessionCookieName].MaxAge, "counted from the deployment's time")
	require.Contains(t, cookies, challengeCookieName)
	assert.Negative(t, cookies[challengeCookieName].MaxAge, "an unfinished sign-in is cleared")
	var current struct{ Data struct{ TOTPRequired bool } }
	getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	assert.True(t, current.Data.TOTPRequired)
	resp, err = client.Get(api.URL.JoinPath("/api/v0/connected-accounts").String())
	require.NoError(t, err)
	assert.Equal(t, http.StatusForbidden, readAnswer(t, resp).StatusCode, "the session can only set up two-factor")
	var sessionAgent, signedInFrom string
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT user_agent, host(signed_in_from) FROM sessions WHERE user_id = $1", created.Data.ID).Scan(&sessionAgent, &signedInFrom))
	assert.Equal(t, userAgent, sessionAgent)
	assert.Equal(t, "127.0.0.1", signedInFrom)
	status, body := postSignIn(t, api, servertest.NewClient(t), setupEmail, setupPassword)
	assert.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.NotContains(t, deployment.Logs(), setupToken)
	assert.NotContains(t, deployment.Logs(), setupPassword)
}

// A setup that fails once the administrator is saved, in the first
// sign-in or in giving back its attempt, answers a server error, and the
// administrator then signs in as usual. One who turned on two-factor
// authentication in that moment gets no session without a code.
func TestSetupFirstSignInFailed(t *testing.T) {
	t.Parallel()
	const refuse = "BEGIN RAISE EXCEPTION 'write refused'; END"
	for _, c := range []struct {
		name string
		// table and event are the write that runs function, at moment.
		table, moment, event, function string
		// next is the body of the administrator's next sign-in.
		next string
	}{
		{"session refused", "sessions", "BEFORE", "INSERT", refuse, signInCompleteBody},
		{"attempt not given back", "sign_in_attempts", "BEFORE", "DELETE", refuse, signInCompleteBody},
		{"two-factor turned on meanwhile", "users", "AFTER", "INSERT", `BEGIN
			INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at, session_id)
			VALUES (NEW.id, '1', 'ciphertext', NEW.created_at, NEW.created_at, gen_random_uuid()); RETURN NULL; END`, signInCodeBody},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
			api := deployment.StartCopy(t, withSetupToken)
			_, err := deployment.DB.Exec(t.Context(), `
				CREATE FUNCTION interfere() RETURNS trigger LANGUAGE plpgsql AS $$ `+c.function+` $$;
				CREATE TRIGGER interfere `+c.moment+` `+c.event+` ON `+c.table+` FOR EACH ROW EXECUTE FUNCTION interfere();`)
			require.NoError(t, err)

			request := servertest.ExpectStatus(setupRequest(t, api, setupToken, setupEmail, setupPassword), http.StatusInternalServerError)
			resp, err := servertest.NewClient(t).Do(request)
			require.NoError(t, err)
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)

			require.Equal(t, http.StatusInternalServerError, resp.StatusCode, "body: %s", body)
			assert.Empty(t, resp.Cookies(), "no session")
			assert.NotContains(t, string(body), "write refused", "the cause stays in the log")
			var role string
			require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT role FROM users WHERE email = $1", setupEmail).Scan(&role))
			assert.Equal(t, "admin", role)
			_, err = deployment.DB.Exec(t.Context(), "DROP TRIGGER interfere ON "+c.table)
			require.NoError(t, err)
			status, body := postSignIn(t, api, servertest.NewClient(t), setupEmail, setupPassword)
			require.Equal(t, http.StatusCreated, status, "body: %s", body)
			assert.JSONEq(t, c.next, string(body))
		})
	}
}

// A setup that is refused signs no one in and saves no account, and
// neither its answer nor the log holds the token, the password or the
// email. Once setup is done, every claim is refused as done, so the status
// is read before the token. The copy whose setup is open has too little
// memory for any password hash, so a refusal that came after one would
// answer 503.
func TestSetupRefused(t *testing.T) {
	t.Parallel()
	noHashMemory := withSetupToken
	noHashMemory.HashMemory = 1
	open := servertest.NewDeployment(t, servertest.Options{Empty: true})
	done := servertest.NewDeployment(t, servertest.Options{Empty: true})
	insertUser(t, done, "admin@example.com", "admin")
	copies := map[*servertest.Deployment]map[bool]*servertest.Copy{
		open: {true: open.StartCopy(t, noHashMemory), false: open.StartCopy(t, servertest.CopyOptions{})},
		done: {true: done.StartCopy(t, withSetupToken), false: done.StartCopy(t, servertest.CopyOptions{})},
	}
	cases := []struct {
		name       string
		deployment *servertest.Deployment
		withToken  bool
		token      string
		email      string
		status     int
		problem    string
	}{
		{"wrong token", open, true, "a-wrong-setup-token-of-32-characters", setupEmail, http.StatusForbidden, setupTokenInvalidType},
		{"empty token", open, true, "", setupEmail, http.StatusForbidden, setupTokenInvalidType},
		{"token one character short", open, true, setupToken[:len(setupToken)-1], setupEmail, http.StatusForbidden, setupTokenInvalidType},
		{"token with a character added", open, true, setupToken + "s", setupEmail, http.StatusForbidden, setupTokenInvalidType},
		{"token with a trailing space", open, true, setupToken + " ", setupEmail, http.StatusForbidden, setupTokenInvalidType},
		{"no token configured", open, false, setupToken, setupEmail, http.StatusConflict, setupUnconfiguredType},
		{"done, right token", done, true, setupToken, setupEmail, http.StatusConflict, setupDoneType},
		{"done, wrong token", done, true, "a-wrong-setup-token-of-32-characters", setupEmail, http.StatusConflict, setupDoneType},
		{"done, no token configured", done, false, setupToken, setupEmail, http.StatusConflict, setupDoneType},
		// The contract's email format lets a zero-width space through;
		// amplop's own check refuses it at the field.
		{"hidden character in the email", open, true, setupToken, "first\u200b@example.com", http.StatusUnprocessableEntity, "/api/v0/problems/validation-error"},
	}

	// Every row writes from the one loopback client while the clock stands
	// still, so the rows must stay well under the HTTP kit's per-client
	// request limit.
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			api := copies[c.deployment][c.withToken]
			users := countRows(t, c.deployment, "users")
			attempts := countRows(t, c.deployment, "sign_in_attempts")

			status, body, cookies := postSetup(t, api, c.token, c.email, setupPassword)

			require.Equal(t, c.status, status, "body: %s", body)
			var problem struct {
				Type   string
				Errors []struct{ Location string }
			}
			require.NoError(t, json.Unmarshal(body, &problem))
			assert.Equal(t, c.problem, problem.Type)
			assert.Empty(t, cookies)
			assert.Zero(t, countRows(t, c.deployment, "sessions"))
			assert.Equal(t, users, countRows(t, c.deployment, "users"))
			for _, secret := range []string{setupToken, setupPassword, c.email} {
				assert.NotContains(t, string(body), secret)
				assert.NotContains(t, c.deployment.Logs(), secret)
			}
			if c.status == http.StatusUnprocessableEntity {
				// The web app marks the field the location names.
				require.Len(t, problem.Errors, 1)
				assert.Equal(t, "body.email", problem.Errors[0].Location)
				assert.Equal(t, attempts, countRows(t, c.deployment, "sign_in_attempts"), "a refused email reserves no attempt")
			}
		})
	}
}

// Setup attempts count against the client's address, with no email: a
// refused claim keeps its attempt, a successful one gives its own back, a
// full limit refuses even the right token, and a body the contract
// refuses is no attempt.
func TestSetupThrottled(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	api := deployment.StartCopy(t, withSetupToken)

	status, body, _ := postSetup(t, api, setupToken, setupEmail, "too short")
	require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
	assert.Empty(t, setupAttempts(t, deployment), "a body the contract refuses")

	status, body, _ = postSetup(t, api, "a-wrong-setup-token-of-32-characters", setupEmail, setupPassword)
	require.Equal(t, http.StatusForbidden, status, "body: %s", body)
	assert.Equal(t, []string{"127.0.0.1/32"}, setupAttempts(t, deployment), "a wrong token")

	status, body, _ = postSetup(t, api, setupToken, setupEmail, setupPassword)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	assert.Equal(t, []string{"127.0.0.1/32"}, setupAttempts(t, deployment), "a success keeps the earlier failure")

	full := servertest.NewDeployment(t, servertest.Options{Empty: true})
	fullAPI := full.StartCopy(t, withSetupToken)
	// The client's limit (session's clientLimit), filled at the deployment's
	// time; real requests would meet the kit's per-client request limit
	// first.
	const clientLimit = 50
	_, err := full.DB.Exec(t.Context(), `INSERT INTO sign_in_attempts (email, client_prefix, created_at)
		SELECT NULL, '127.0.0.1/32', $1 FROM generate_series(1, $2)`, full.Clock.Now(), clientLimit)
	require.NoError(t, err)

	resp, err := servertest.NewClient(t).Do(setupRequest(t, fullAPI, setupToken, setupEmail, setupPassword))
	require.NoError(t, err)
	got := readAnswer(t, resp)

	require.Equal(t, http.StatusTooManyRequests, got.StatusCode)
	assert.NotEmpty(t, got.Header.Get("Retry-After"))
	assert.Zero(t, countRows(t, full, "users"))
}

// Two claims at once create one administrator: the second waits for the
// first and is refused as done.
func TestSetupConcurrent(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	api := deployment.StartCopy(t, withSetupToken)
	holder := takeLocks(t, deployment, "LOCK TABLE users IN SHARE ROW EXCLUSIVE MODE")

	statuses := make([]int, 2)
	var waits []<-chan error
	for i, email := range []string{"first@example.com", "second@example.com"} {
		client := servertest.NewClient(t)
		request := setupRequest(t, api, setupToken, email, setupPassword)
		waits = append(waits, postgrestest.Blocked(t, deployment.DB, func() error {
			resp, err := client.Do(request)
			if err != nil {
				return err
			}
			defer resp.Body.Close()
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				return err
			}
			statuses[i] = resp.StatusCode
			if statuses[i] == http.StatusConflict && !strings.Contains(string(body), setupDoneType) {
				statuses[i] = 0
			}
			return nil
		}, "claim %d did not wait for the table lock", i))
	}
	require.NoError(t, holder.Rollback(t.Context()))
	for _, wait := range waits {
		require.NoError(t, postgrestest.Receive(t, wait, "a claim did not end"))
	}

	assert.ElementsMatch(t, []int{http.StatusCreated, http.StatusConflict}, statuses)
	assert.Equal(t, 1, countRows(t, deployment, "users"))
}

// setupRequest returns a request to api's setup with token, email and
// password, as the web app sends it.
func setupRequest(t *testing.T, api *servertest.Copy, token, email, password string) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]string{"token": token, "email": email, "password": password})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, api.URL.JoinPath("/api/v0/setup").String(), strings.NewReader(string(body)))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	return request
}

// postSetup sends a setup with token, email and password to api from a
// client of its own, and returns the answer's status, body and cookies.
func postSetup(t *testing.T, api *servertest.Copy, token, email, password string) (int, []byte, []*http.Cookie) {
	t.Helper()
	resp, err := servertest.NewClient(t).Do(setupRequest(t, api, token, email, password))
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body, resp.Cookies()
}

// setupStatus returns the setup status api answers.
func setupStatus(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy) string {
	t.Helper()
	var answer struct{ Data struct{ Status string } }
	getJSON(t, deployment.Client, api.URL.JoinPath("/api/v0/setup").String(), http.StatusOK, &answer)
	return answer.Data.Status
}

// setupAttempts returns the client prefix of each setup attempt saved,
// oldest first.
func setupAttempts(t *testing.T, deployment *servertest.Deployment) []string {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT client_prefix FROM sign_in_attempts WHERE email IS NULL ORDER BY id")
	require.NoError(t, err)
	defer rows.Close()
	prefixes := []string{}
	for rows.Next() {
		var prefix string
		require.NoError(t, rows.Scan(&prefix))
		prefixes = append(prefixes, prefix)
	}
	require.NoError(t, rows.Err())
	return prefixes
}

// insertUser saves an account with email and role by SQL, as an operator
// could, and returns its ID.
func insertUser(t *testing.T, deployment *servertest.Deployment, email, role string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"INSERT INTO users (email, password_hash, role, created_at) VALUES ($1, 'unused', $2, $3) RETURNING id",
		email, role, deployment.Clock.Now()).Scan(&id))
	return id
}

// countRows returns how many rows table holds.
func countRows(t *testing.T, deployment *servertest.Deployment, table string) int {
	t.Helper()
	return savedRows(t, deployment, "SELECT count(*) FROM "+pgx.Identifier{table}.Sanitize())
}
