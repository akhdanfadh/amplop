package apitests

import (
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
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
		assert.Contains(t, deployment.Logs(), `level=WARN msg="gmail connect failed"`)
		assert.NotContains(t, deployment.Logs(), state)
		assert.NotContains(t, deployment.Logs(), "server_error")
	})

	// Google failing is a warning: amplop has an answer for it, and nothing
	// of its own is broken.
	t.Run("google fails", func(t *testing.T) {
		for _, c := range []struct{ name, method, path string }{
			{"at the code exchange", http.MethodPost, tokenPath},
			{"at the mailbox's profile", http.MethodGet, profilePath},
		} {
			t.Run(c.name, func(t *testing.T) {
				// Given a connection whose call waits for Google's answer.
				_, consent := startConnect(t, api, member, connect)
				callback := callbackRequest(t, api, deployment.Gmail.Consent(t, consent, "blair@example.com"))
				held := deployment.Gmail.Hold(t, c.method, c.path)
				before := len(api.Logs())
				answered := sendAway(member, callback)

				// When Google fails.
				held.Answer(t, http.StatusBadGateway)
				got := <-answered

				// Then the member lands on the page, and the log warns.
				require.NoError(t, got.err)
				assert.Equal(t, "/connected-accounts?outcome=failed", got.header.Get("Location"))
				assert.Contains(t, api.Logs()[before:], `level=WARN msg="gmail connect failed"`)
			})
		}
	})

	// A failure of amplop's own is an error in the log, as its 500 would be in
	// any other request, though the member still lands on the page.
	t.Run("not saved", func(t *testing.T) {
		// Given a connection whose profile read waits for Gmail's answer.
		_, consent := startConnect(t, api, member, connect)
		callback := callbackRequest(t, api, deployment.Gmail.Consent(t, consent, "blair@example.com"))
		held := deployment.Gmail.Hold(t, http.MethodGet, profilePath)
		before := len(api.Logs())
		answered := sendAway(member, callback)
		held.Accepted(t)

		// When the database cannot save the account.
		_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE connected_accounts RENAME COLUMN refresh_token_ciphertext TO gone")
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := deployment.DB.Exec(context.Background(), "ALTER TABLE connected_accounts RENAME COLUMN gone TO refresh_token_ciphertext")
			assert.NoError(t, err)
		})
		held.Release(t)
		got := <-answered

		// Then
		require.NoError(t, got.err)
		assert.Equal(t, "/connected-accounts?outcome=failed", got.header.Get("Location"))
		assert.Contains(t, api.Logs()[before:], `level=ERROR msg="gmail connect failed"`)
	})

	// A session amplop cannot check is a failure of its own too, not a
	// connection that expired.
	t.Run("session not checked", func(t *testing.T) {
		// Given a connection Google sent back, and a database that cannot
		// read sessions.
		_, consent := startConnect(t, api, member, connect)
		back := deployment.Gmail.Consent(t, consent, "blair@example.com")
		_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE transient.sessions RENAME TO gone")
		require.NoError(t, err)
		t.Cleanup(func() {
			_, err := deployment.DB.Exec(context.Background(), "ALTER TABLE transient.gone RENAME TO sessions")
			assert.NoError(t, err)
		})
		before := len(api.Logs())

		// When the browser follows the redirect.
		outcome := finishConnect(t, api, member, back)

		// Then
		assert.Equal(t, "failed", outcome)
		assert.Contains(t, api.Logs()[before:], `level=ERROR msg="gmail connect failed"`)
	})

	// A member who closes the tab while Google is asked ends the flow, which
	// is no failure to warn of.
	t.Run("client left", func(t *testing.T) {
		for _, c := range []struct{ name, method, path string }{
			{"at the code exchange", http.MethodPost, tokenPath},
			{"at the mailbox's profile", http.MethodGet, profilePath},
		} {
			t.Run(c.name, func(t *testing.T) {
				// Given a connection whose call waits for Google's answer.
				_, consent := startConnect(t, api, member, connect)
				callback := callbackRequest(t, api, deployment.Gmail.Consent(t, consent, "blair@example.com"))
				held := deployment.Gmail.Hold(t, c.method, c.path)
				ctx, leave := context.WithCancel(t.Context())
				before := len(api.Logs())
				answered := sendAway(member, callback.WithContext(ctx))
				held.Accepted(t)

				// When the client leaves.
				leave()

				// Then its request ends as one a client left, and no line warns.
				require.ErrorIs(t, (<-answered).err, context.Canceled)
				require.Eventually(t, func() bool { return strings.Contains(api.Logs()[before:], "status=499") },
					10*time.Second, 20*time.Millisecond, "the request did not end as a client that left")
				assert.Regexp(t, `level=INFO msg=request method=GET path=\S+ status=499 `, api.Logs()[before:])
				assert.Contains(t, loggedCause(t, api.Logs()[before:], "client-closed-request"), context.Canceled.Error())
				assert.NotContains(t, api.Logs()[before:], "gmail connect failed")
			})
		}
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
	deactivated, body := changeMember(t, api, admin, memberID(t, deployment, servertest.MemberEmail), "deactivate")
	held.Release(t)
	// The callback saves the first sync before it answers, so the wait
	// below finds the sync once the answer is in.
	location := <-landed
	deployment.WaitForJobs(t)

	// Then the account is saved, and its first sync asked Google for no
	// token: the exchange was the only token request.
	require.Equal(t, http.StatusOK, deactivated, "body: %s", body)
	assert.Equal(t, "/connected-accounts?outcome=connected", location)
	var accounts int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM connected_accounts").Scan(&accounts))
	assert.Equal(t, 1, accounts)
	assert.Equal(t, 1, deployment.Gmail.Requests(http.MethodPost, tokenPath))
}

// A connection that comes back from Google once maintenance keeps the member
// out ends as expired: it saves nothing and asks Google for no token.
func TestConnectedAccountConnectMaintenance(t *testing.T) {
	t.Parallel()
	// Given a member at Google's consent page as maintenance starts.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	_, consent := startConnect(t, api, member, connectedAccountsPath+"/google")
	back := deployment.Gmail.Consent(t, consent, "alex@example.com")
	startMaintenance(t, deployment)

	// When
	outcome := finishConnect(t, api, member, back)

	// Then
	assert.Equal(t, "expired", outcome)
	assert.Zero(t, deployment.Gmail.Requests(http.MethodPost, tokenPath))
	var accounts int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM connected_accounts").Scan(&accounts))
	assert.Zero(t, accounts)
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
	_, err := holder.Exec(t.Context(), "DELETE FROM transient.sessions WHERE user_id = (SELECT id FROM users WHERE email = $1)", servertest.MemberEmail)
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
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT created_at, expires_at FROM transient.connect_states").Scan(&createdAt, &expiresAt))
	assert.WithinDuration(t, at, createdAt, 0)
	assert.WithinDuration(t, at.Add(connectedaccount.StateLifetime), expiresAt, 0)
}
