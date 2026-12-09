package apitests

import (
	"bytes"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// An email typed in another case, with spaces around it, signs in to its
// account.
func TestSessionSignInEmail(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)

	status, body := postSignIn(t, api, client, " \tMEMBER@Example.COM\t", servertest.MemberPassword)

	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	var current struct{ Data struct{ Email string } }
	getJSON(t, client, api.URL.JoinPath("/api/v0/sessions/current").String(), http.StatusOK, &current)
	assert.Equal(t, servertest.MemberEmail, current.Data.Email)
}

// A wrong password and an unknown email get the same answer, so it does not
// tell whether an account exists. A password counts as typed.
func TestSessionSignInRefused(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)
	wantStatus, want := postSignIn(t, api, client, servertest.MemberEmail, "a wrong password")
	require.Equal(t, http.StatusUnauthorized, wantStatus, "body: %s", want)
	var problem struct{ Type string }
	require.NoError(t, json.Unmarshal(want, &problem))
	require.Equal(t, "/api/v0/problems/invalid-credentials", problem.Type)
	cases := map[string]struct{ email, password string }{
		"a password with a space added": {servertest.MemberEmail, servertest.MemberPassword + " "},
		"an unknown email":              {"nobody@example.com", servertest.MemberPassword},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			status, body := postSignIn(t, api, client, c.email, c.password)

			assert.Equal(t, wantStatus, status)
			assert.JSONEq(t, string(want), string(body))
		})
	}
}

// The password of account's dummy hash, which an unknown email is checked
// against, is refused like any other and counts toward the sign-in limit,
// so it cannot be tried without end.
func TestSessionSignInDummyPassword(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	client := servertest.NewClient(t)

	// The failures one email may have from one client (session's
	// pairLimit), which the test's clock never refills.
	const pairFailures = 5
	for range pairFailures {
		status, body := postSignIn(t, api, client, "nobody@example.com", "amplop dummy password")
		require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
	}

	status, body := postSignIn(t, api, client, "nobody@example.com", "amplop dummy password")

	// A wider limit refuses later too, so the 429 must come right here.
	require.Equal(t, http.StatusTooManyRequests, status, "body: %s", body)
}

// An email the contract's format lets through but amplop's own check
// refuses, e.g. one with a zero-width space, is refused at its field.
func TestSessionSignInInvalidEmail(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})

	status, body := postSignIn(t, api, deployment.Client, "member\u200b@example.com", servertest.MemberPassword)

	require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
	var problem struct {
		Type   string
		Errors []struct{ Location, Message string }
	}
	require.NoError(t, json.Unmarshal(body, &problem))
	assert.Equal(t, "/api/v0/problems/validation-error", problem.Type)
	assert.Equal(t, []struct{ Location, Message string }{
		{"body.email", "Enter an email address, like name@example.com."},
	}, problem.Errors)
}

// A stored password hash that cannot be read fails the sign-in as a server
// error, not as a wrong password.
func TestSessionSignInDamagedHash(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET password_hash = 'damaged' WHERE email = $1", servertest.MemberEmail)
	require.NoError(t, err)

	request := servertest.ExpectStatus(signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword), http.StatusInternalServerError)

	status, body := sendRequest(t, deployment.Client, request)

	require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
	var problem struct{ Type string }
	require.NoError(t, json.Unmarshal(body, &problem))
	assert.Equal(t, "/api/v0/problems/internal-error", problem.Type)
}

// A database that fails the account's read fails the sign-in as a server
// error, not as a wrong password.
func TestSessionSignInDatabaseError(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE users RENAME COLUMN password_hash TO password_hash_gone")
	require.NoError(t, err)

	request := servertest.ExpectStatus(signInRequest(t, api, servertest.MemberEmail, servertest.MemberPassword), http.StatusInternalServerError)

	status, body := sendRequest(t, deployment.Client, request)

	require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
}

// postSignIn sends email and password to api's sign-in with client, as the
// web app does, and returns the answer's status and body.
func postSignIn(t *testing.T, api *servertest.Copy, client *http.Client, email, password string) (int, []byte) {
	t.Helper()
	return sendRequest(t, client, signInRequest(t, api, email, password))
}

// signInRequest returns a request to api's sign-in with email and
// password.
func signInRequest(t *testing.T, api *servertest.Copy, email, password string) *http.Request {
	t.Helper()
	body, err := json.Marshal(map[string]string{"email": email, "password": password})
	require.NoError(t, err)
	request, err := http.NewRequestWithContext(t.Context(), http.MethodPost, api.URL.JoinPath("/api/v0/sessions").String(), bytes.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	return request
}
