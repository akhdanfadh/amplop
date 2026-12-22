package apitests

import (
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/server/servertest"
)

// A connection starts at Google's consent page and ends on the web app's
// landing route with an outcome, whatever Google or the browser sends
// back. The subtests run in order on one deployment, each from where the
// last left the member's accounts.
func TestConnectedAccountConnect(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	connect := connectedAccountsPath + "/google"

	// The address is Google's page for amplop's client, with a PKCE
	// challenge and amplop's callback.
	t.Run("consent page", func(t *testing.T) {
		started, consent := startConnect(t, api, member, connect)

		require.Equal(t, http.StatusOK, started.StatusCode)
		page, err := url.Parse(consent)
		require.NoError(t, err)
		assert.Equal(t, deployment.Gmail.BaseURL.Host, page.Host)
		assert.Equal(t, "/o/oauth2/v2/auth", page.Path)
		query := page.Query()
		assert.NotEmpty(t, query.Get("state"))
		assert.NotEmpty(t, query.Get("code_challenge"))
		assert.Equal(t, "S256", query.Get("code_challenge_method"))
		assert.Equal(t, servertest.PublicURL+"/api/v0/connected-accounts/google/callback", query.Get("redirect_uri"))
	})

	var account int64
	t.Run("connected", func(t *testing.T) {
		outcome := connectAs(t, deployment, api, member, connect, "alex@example.com")

		require.Equal(t, "connected", outcome)
		listed := listAccounts(t, api, member)
		require.Len(t, listed, 1)
		assert.Equal(t, "alex@example.com", listed[0].Email)
		account = listed[0].ID
	})

	t.Run("already connected", func(t *testing.T) {
		outcome := connectAs(t, deployment, api, member, connect, "alex@example.com")

		assert.Equal(t, "already-connected", outcome)
		assert.Len(t, listAccounts(t, api, member), 1)
	})

	// A reconnect replaces the account's refresh token, keeping the account.
	t.Run("reconnected", func(t *testing.T) {
		before := storedRefreshToken(t, deployment, api, account)

		outcome := connectAs(t, deployment, api, member, reconnectPath(account), "alex@example.com")

		assert.Equal(t, "connected", outcome)
		listed := listAccounts(t, api, member)
		require.Len(t, listed, 1)
		assert.Equal(t, account, listed[0].ID)
		assert.NotEqual(t, before, storedRefreshToken(t, deployment, api, account))
	})

	// Another Google account would read and send another mailbox under
	// this account's name.
	t.Run("different account", func(t *testing.T) {
		before := storedRefreshToken(t, deployment, api, account)

		outcome := connectAs(t, deployment, api, member, reconnectPath(account), "blair@example.com")

		assert.Equal(t, "different-account", outcome)
		listed := listAccounts(t, api, member)
		require.Len(t, listed, 1)
		assert.Equal(t, "alex@example.com", listed[0].Email)
		assert.Equal(t, before, storedRefreshToken(t, deployment, api, account))
	})

	t.Run("email not verified", func(t *testing.T) {
		outcome := connectAs(t, deployment, api, member, connect, "unverified@example.com")

		assert.Equal(t, "email-not-verified", outcome)
		assert.Len(t, listAccounts(t, api, member), 1)
	})

	// The emulator's page cannot decline, so the redirect Google sends then
	// is given directly.
	t.Run("cancelled", func(t *testing.T) {
		_, consent := startConnect(t, api, member, connect)
		page, err := url.Parse(consent)
		require.NoError(t, err)
		back := &url.URL{Path: "/api/v0/connected-accounts/google/callback", RawQuery: url.Values{
			"state": {page.Query().Get("state")}, "error": {"access_denied"},
		}.Encode()}

		outcome := finishConnect(t, api, member, back)

		assert.Equal(t, "cancelled", outcome)
	})

	// An error Google sends that the member cannot fix lands as failed, and
	// is logged without the state or the query string.
	t.Run("failed", func(t *testing.T) {
		_, consent := startConnect(t, api, member, connect)
		page, err := url.Parse(consent)
		require.NoError(t, err)
		state := page.Query().Get("state")
		back := &url.URL{Path: "/api/v0/connected-accounts/google/callback", RawQuery: url.Values{
			"state": {state}, "error": {"server_error"},
		}.Encode()}

		outcome := finishConnect(t, api, member, back)

		assert.Equal(t, "failed", outcome)
		assert.Contains(t, deployment.Logs(), "gmail connect failed")
		assert.NotContains(t, deployment.Logs(), state)
		assert.NotContains(t, deployment.Logs(), "server_error")
	})

	// A state works once: the redirect followed again finds it used.
	t.Run("state used twice", func(t *testing.T) {
		_, consent := startConnect(t, api, admin, connect)
		back := deployment.Gmail.Consent(t, consent, "blair@example.com")
		require.Equal(t, "connected", finishConnect(t, api, admin, back))
		exchanges := deployment.Gmail.Requests(http.MethodPost, tokenPath)

		outcome := finishConnect(t, api, admin, back)

		assert.Equal(t, "expired", outcome)
		assert.Len(t, listAccounts(t, api, admin), 1)
		assert.Equal(t, exchanges, deployment.Gmail.Requests(http.MethodPost, tokenPath), "a refused state reaches Google with nothing")
	})

	// A redirect without the session that started it lands as expired, and
	// takes the state, so the session's own visit cannot use it either.
	t.Run("no session", func(t *testing.T) {
		_, consent := startConnect(t, api, member, connect)
		back := deployment.Gmail.Consent(t, consent, "blair@example.com")
		exchanges := deployment.Gmail.Requests(http.MethodPost, tokenPath)

		outcome := finishConnect(t, api, deployment.Client, back)
		again := finishConnect(t, api, member, back)

		assert.Equal(t, "expired", outcome)
		assert.Equal(t, "expired", again)
		assert.Len(t, listAccounts(t, api, member), 1)
		assert.Equal(t, exchanges, deployment.Gmail.Requests(http.MethodPost, tokenPath), "a refused state reaches Google with nothing")
	})

	// Another member's account is answered as a missing one.
	t.Run("other member's account", func(t *testing.T) {
		resp, err := admin.Post(api.URL.JoinPath(reconnectPath(account)).String(), "application/json", nil)
		require.NoError(t, err)
		var problem struct{ Type string }
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&problem))
		got := readAnswer(t, resp)

		assert.Equal(t, http.StatusNotFound, got.StatusCode)
		assert.Equal(t, "/api/v0/problems/connected-account-not-found", problem.Type)
	})

	// A member may leave so many starts unfinished, each counting until its
	// state expires; the next waits until the oldest does.
	t.Run("start limit", func(t *testing.T) {
		var answers []int
		for range 5 {
			started, _ := startConnect(t, api, admin, connect)
			answers = append(answers, started.StatusCode)
		}

		refused, _ := startConnect(t, api, admin, connect)

		assert.Equal(t, slices.Repeat([]int{http.StatusOK}, 5), answers)
		assert.Equal(t, http.StatusTooManyRequests, refused.StatusCode)
		assert.Equal(t, strconv.Itoa(int((10 * time.Minute).Seconds())), refused.Header.Get("Retry-After"))
	})

	// A state lasts 10 minutes. Last, as it moves the clock, by which amplop
	// checks the emulator's ID tokens.
	t.Run("expired", func(t *testing.T) {
		_, consent := startConnect(t, api, member, connect)
		back := deployment.Gmail.Consent(t, consent, "blair@example.com")
		deployment.Clock.Advance(10 * time.Minute)
		exchanges := deployment.Gmail.Requests(http.MethodPost, tokenPath)

		outcome := finishConnect(t, api, member, back)

		assert.Equal(t, "expired", outcome)
		assert.Len(t, listAccounts(t, api, member), 1)
		assert.Equal(t, exchanges, deployment.Gmail.Requests(http.MethodPost, tokenPath), "a refused state reaches Google with nothing")
	})
}

// A connect that Google answers after an administrator deactivated the
// member is saved as one made before, and no Gmail work runs for it: its
// first sync asks Google for no token.
func TestConnectedAccountDeactivatedDuringConnect(t *testing.T) {
	t.Parallel()

	// Given a member's connect whose code exchange Google has answered,
	// the answer held.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, admin := deployment.Member(t), deployment.Admin(t)
	_, consent := startConnect(t, api, member, connectedAccountsPath+"/google")
	back := deployment.Gmail.Consent(t, consent, "alex@example.com")
	held := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)
	callback := callbackRequest(t, api, back)
	landed := make(chan string, 1)
	go func() {
		// The goroutine may not fail the test: an error lands as no
		// address, which the check below refuses.
		resp, err := member.Do(callback)
		if err != nil {
			landed <- ""
			return
		}
		resp.Body.Close()
		landed <- resp.Header.Get("Location")
	}()
	held.Accepted(t)

	// When an administrator deactivates the member, and Google's answer
	// arrives.
	deactivated := post(t, admin, api.URL.JoinPath("/api/v0/members", strconv.FormatInt(memberID(t, deployment, servertest.MemberEmail), 10), "deactivate").String(), "")
	held.Release(t)
	// The callback saves the first sync before it answers, so the wait
	// below finds the sync once the answer is in.
	location := <-landed
	deployment.WaitForJobs(t)

	// Then the account is saved, and its first sync asked Google for no
	// token: the exchange was the only token request.
	require.Equal(t, http.StatusOK, deactivated.StatusCode)
	assert.Equal(t, "/connected-accounts?outcome=connected", location)
	var accounts int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM connected_accounts").Scan(&accounts))
	assert.Equal(t, 1, accounts)
	assert.Equal(t, 1, deployment.Gmail.Requests(http.MethodPost, tokenPath))
}

// A start whose session ended while it waited for the member's row
// answers 401, as every signed-in operation does once no session is left.
func TestConnectedAccountConnectSessionEnded(t *testing.T) {
	t.Parallel()

	// Given a hold on the member's row.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)

	// When the member starts a connection, and their sessions end once the
	// start waits for the row.
	answered := sendAway(member, jsonRequest(t, http.MethodPost, api.URL.JoinPath(connectedAccountsPath+"/google").String(), ""))
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the start waits for the member's row")
	_, err := holder.Exec(t.Context(), "DELETE FROM sessions WHERE user_id = (SELECT id FROM users WHERE email = $1)", servertest.MemberEmail)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))
	got := postgrestest.Receive(t, answered, "the start's answer")

	// Then it is refused as the end of the session.
	require.NoError(t, got.err)
	assert.Equal(t, http.StatusUnauthorized, got.status, string(got.body))
}

// A start that waited for the member's row counts from when it got the
// row, so the wait takes nothing from the time to finish at Google.
func TestConnectedAccountConnectCountedFromLock(t *testing.T) {
	t.Parallel()

	// Given a member's start that waits for the held row of the member.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	holder := takeLocks(t, deployment, "SELECT id FROM users WHERE email = $1 FOR UPDATE", servertest.MemberEmail)
	answered := sendAway(member, jsonRequest(t, http.MethodPost, api.URL.JoinPath(connectedAccountsPath+"/google").String(), ""))
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the start waits for the member's row")

	// When it gets the row a minute later.
	deployment.Clock.Advance(time.Minute)
	at := deployment.Clock.Now()
	require.NoError(t, holder.Rollback(t.Context()))
	got := postgrestest.Receive(t, answered, "the start's answer")

	// Then its state is dated from that moment, and lasts its whole time.
	require.NoError(t, got.err)
	require.Equal(t, http.StatusOK, got.status, string(got.body))
	var createdAt, expiresAt time.Time
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT created_at, expires_at FROM connect_states").Scan(&createdAt, &expiresAt))
	assert.WithinDuration(t, at, createdAt, 0)
	assert.WithinDuration(t, at.Add(connectedaccount.StateLifetime), expiresAt, 0)
}
