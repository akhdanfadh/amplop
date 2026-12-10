package apitests

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
)

// The Google calls the connected account tests count.
const (
	tokenPath   = "/oauth2/token"
	revokePath  = "/oauth2/revoke"
	profilePath = "/gmail/v1/users/me/profile"
	historyPath = "/gmail/v1/users/me/history"
	labelsPath  = "/gmail/v1/users/me/labels"
	// messagesPath lists a mailbox's messages, as a full sync's copy does.
	messagesPath = "/gmail/v1/users/me/messages"
)

// accountsSeed is three Google accounts: alex and blair, each with a
// message, and one whose email Google has not verified. alex's and
// blair's Google IDs are fixed, so a test can look for them in an answer.
var accountsSeed = googleemulator.Seed{
	Users: []googleemulator.User{
		{Email: "alex@example.com", Name: "Alex", UID: alexSubject},
		{Email: "blair@example.com", Name: "Blair", UID: blairSubject},
		{Email: "unverified@example.com", Name: "Unverified", Unverified: true},
	},
	Messages: []googleemulator.Message{
		{ID: "m1", Mailbox: "alex@example.com", From: "Blair <blair@example.com>", Subject: "Hello", Body: "Hi Alex"},
		{ID: "m2", Mailbox: "blair@example.com", From: "Alex <alex@example.com>", Subject: "Hello", Body: "Hi Blair"},
	},
}

// Google's IDs for alex and blair in [accountsSeed].
const (
	alexSubject  = "100000000000000000001"
	blairSubject = "100000000000000000002"
)

// The workflows the connected account tests wait for, by the names DBOS
// keeps.
const (
	syncWorkflow           = "amplop.sync"
	accountRemovalWorkflow = "amplop.account-removal"
)

// connectedAccountsPath is the operations' path under api's address.
const connectedAccountsPath = "/api/v0/connected-accounts"

// listedAccount is what a test reads of one account in the list.
type listedAccount struct {
	ID                  int64
	Email               string
	Status              string
	Name                *string
	NeedsReconnectSince *time.Time `json:"needsReconnectSince"`
	AllowedActions      []string   `json:"allowedActions"`
	Sync                struct {
		Status       string
		LastSyncedAt *time.Time `json:"lastSyncedAt"`
		Failure      *string
	}
}

// listAccounts returns client's connected accounts as api lists them.
func listAccounts(t testing.TB, api *servertest.Copy, client *http.Client) []listedAccount {
	t.Helper()
	var list struct {
		Data struct{ Accounts []listedAccount }
	}
	getJSON(t, client, api.URL.JoinPath(connectedAccountsPath).String(), http.StatusOK, &list)
	return list.Data.Accounts
}

// startConnect asks api, as client, to start a connection at path, e.g.
// [connectedAccountsPath]+"/google", and returns the answer with Google's
// consent page, empty unless the answer is 200.
func startConnect(t testing.TB, api *servertest.Copy, client *http.Client, path string) (answer, string) {
	t.Helper()
	resp, err := client.Post(api.URL.JoinPath(path).String(), "application/json", nil)
	require.NoError(t, err)
	var started struct{ Data struct{ URL string } }
	if resp.StatusCode == http.StatusOK {
		require.NoError(t, json.NewDecoder(resp.Body).Decode(&started))
	}
	return readAnswer(t, resp), started.Data.URL
}

// finishConnect follows Google's redirect back to api, as client's browser
// does with a page load, and returns the outcome the landing route reads.
func finishConnect(t testing.TB, api *servertest.Copy, client *http.Client, back *url.URL) string {
	t.Helper()
	resp, err := client.Do(callbackRequest(t, api, back))
	require.NoError(t, err)
	got := readAnswer(t, resp)
	require.Equal(t, http.StatusSeeOther, got.StatusCode)
	landing, err := url.Parse(got.Header.Get("Location"))
	require.NoError(t, err)
	require.Equal(t, "/connected-accounts", landing.Path)
	return landing.Query().Get("outcome")
}

// callbackRequest returns the page load of Google's redirect back to api,
// as a browser makes it.
func callbackRequest(t testing.TB, api *servertest.Copy, back *url.URL) *http.Request {
	t.Helper()
	callback := api.URL.JoinPath(back.Path)
	callback.RawQuery = back.RawQuery
	request, err := http.NewRequest(http.MethodGet, callback.String(), nil)
	require.NoError(t, err)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	request.Header.Set("Sec-Fetch-Mode", "navigate")
	request.Header.Set("Sec-Fetch-Dest", "document")
	return request
}

// connectAs starts a connection at path for client, agrees on Google's
// consent page as email, follows the redirect back, and returns the
// outcome.
func connectAs(t testing.TB, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client, path, email string) string {
	t.Helper()
	started, consent := startConnect(t, api, client, path)
	require.Equal(t, http.StatusOK, started.StatusCode)
	return finishConnect(t, api, client, deployment.Gmail.Consent(t, consent, email))
}

// reconnectPath is the path that reconnects account.
func reconnectPath(account int64) string {
	return connectedAccountsPath + "/" + strconv.FormatInt(account, 10) + "/reconnect"
}

// memberID returns the ID of the member with email.
func memberID(t testing.TB, deployment *servertest.Deployment, email string) int64 {
	t.Helper()
	var id int64
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT id FROM users WHERE email = $1", email).Scan(&id))
	return id
}

// storedRefreshToken returns account's refresh token as amplop stored it,
// opened with api's keys, as a member's revoke at Google needs it.
//
// NOTE: the owner repeats connectedaccount's tokenOwner, whose bytes that
// package's TestTokenOwner holds.
func storedRefreshToken(t testing.TB, deployment *servertest.Deployment, api *servertest.Copy, account int64) string {
	t.Helper()
	var userID int64
	var keyID string
	var ciphertext []byte
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT user_id, refresh_token_key_id, refresh_token_ciphertext FROM connected_accounts WHERE id = $1", account).Scan(&userID, &keyID, &ciphertext))
	owner := "connected-account:" + strconv.FormatInt(userID, 10) + ":" + strconv.FormatInt(account, 10) + ":google-refresh-token"
	token, err := api.Config.Encryption.Open(keyID, ciphertext, owner)
	require.NoError(t, err)
	return token.Reveal()
}

// disconnect disconnects client's account through api.
func disconnect(t testing.TB, api *servertest.Copy, client *http.Client, account int64) {
	t.Helper()
	request, err := http.NewRequest(http.MethodDelete, api.URL.JoinPath(connectedAccountsPath, strconv.FormatInt(account, 10)).String(), nil)
	require.NoError(t, err)
	resp, err := client.Do(request)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, readAnswer(t, resp).StatusCode)
}

// syncNow fires the sync schedule, which syncs every account due, and
// waits for the syncs to end.
func syncNow(t testing.TB, deployment *servertest.Deployment) {
	t.Helper()
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	deployment.WaitForJobs(t)
}

// An account is connected at the deployment clock's time.
func TestConnectedAccountCreatedAt(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	deployment.Clock.Advance(30 * time.Minute)

	connectGmail(t, deployment, api, member)

	var accounts struct {
		Data struct {
			Accounts []struct{ CreatedAt time.Time }
		}
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	require.Len(t, accounts.Data.Accounts, 1)
	assert.Equal(t, deployment.Clock.Now(), accounts.Data.Accounts[0].CreatedAt)
}

// Syncing has not stopped while a run of the sync schedule succeeded
// within [mailsync.StoppedAfter] of real time, the clock DBOS dates its
// runs by: moving the deployment's clock past it does not stop it.
func TestSyncNotStoppedAfterRun(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	deployment.WaitForJobs(t)

	deployment.Clock.Advance(2 * mailsync.StoppedAfter)

	var accounts struct{ Data struct{ SyncStopped bool } }
	getJSON(t, deployment.Member(t), api.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	assert.False(t, accounts.Data.SyncStopped)
}

// The jobs that call Gmail take an access token for the account in each
// step, and what Google answers to the refresh decides what they may do.
// The subtests run in order on one account, each from where the last
// left it.
func TestConnectedAccountToken(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	gmail := deployment.Gmail
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", "alex@example.com"))
	deployment.WaitForJobs(t)
	account := listAccounts(t, api, member)[0].ID

	// A member who removes amplop's access at Google ends the access token
	// amplop keeps from connect's sync, and the refresh token: the account
	// then needs a reconnect, and offers nothing that calls Gmail until it
	// has one.
	t.Run("refused", func(t *testing.T) {
		gmail.Revoke(t, storedRefreshToken(t, deployment, api, account))

		syncNow(t, deployment)

		listed := listAccounts(t, api, member)
		assert.Equal(t, "needs-reconnect", listed[0].Status)
		assert.NotNil(t, listed[0].NeedsReconnectSince)
		assert.NotContains(t, listed[0].AllowedActions, "sync", "an account Google refused does not sync")
		asked := gmail.Requests(http.MethodPost, tokenPath)
		syncNow(t, deployment)
		assert.Equal(t, asked, gmail.Requests(http.MethodPost, tokenPath), "no token is asked for until a reconnect")
	})

	t.Run("reconnected", func(t *testing.T) {
		outcome := connectAs(t, deployment, api, member, reconnectPath(account), "alex@example.com")

		require.Equal(t, "connected", outcome)
		listed := listAccounts(t, api, member)
		assert.Equal(t, "usable", listed[0].Status)
		assert.Nil(t, listed[0].NeedsReconnectSince)
	})

	// A token request that gets no answer, e.g. in an outage, fails the
	// step, which tries again; the account still needs no reconnect. The
	// reconnect's new refresh token has no access token kept yet.
	t.Run("google fails", func(t *testing.T) {
		held := gmail.Hold(t, http.MethodPost, tokenPath)

		_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
		require.NoError(t, err)
		held.Drop(t)
		deployment.WaitForJobs(t)

		listed := listAccounts(t, api, member)
		assert.Equal(t, "usable", listed[0].Status)
		assert.Nil(t, listed[0].NeedsReconnectSince)
	})

	// An access token lasts as Google's expires_in says, an hour at the
	// emulator; amplop trades it again 5 minutes before it ends.
	t.Run("kept", func(t *testing.T) {
		traded := gmail.Requests(http.MethodPost, tokenPath)

		syncNow(t, deployment)
		deployment.Clock.Advance(54 * time.Minute)
		syncNow(t, deployment)
		kept := gmail.Requests(http.MethodPost, tokenPath)
		deployment.Clock.Advance(time.Minute)
		syncNow(t, deployment)

		assert.Equal(t, traded, kept, "the token traded at the last sync serves the next syncs")
		assert.Equal(t, traded+1, gmail.Requests(http.MethodPost, tokenPath), "5 minutes before its end it is traded again")
	})

	// A token is kept only for the refresh token it was traded for, so the
	// sync after a reconnect trades the new one. The clock has not moved an
	// hour since connect, so the emulator's ID token is still good.
	t.Run("reconnected while kept", func(t *testing.T) {
		require.Equal(t, "connected", connectAs(t, deployment, api, member, reconnectPath(account), "alex@example.com"))
		asked := gmail.Requests(http.MethodPost, tokenPath)

		syncNow(t, deployment)

		assert.Equal(t, asked+1, gmail.Requests(http.MethodPost, tokenPath))
	})

	// Every token read checks the account first, a kept one's too: a poll
	// whose account is disconnected while it reads the changes takes no
	// token for its next call, the mailbox list.
	t.Run("disconnected while kept", func(t *testing.T) {
		held := gmail.Hold(t, http.MethodGet, historyPath)
		resp, err := member.Post(api.URL.JoinPath(connectedAccountsPath, strconv.FormatInt(account, 10), "sync").String(), "application/json", nil)
		require.NoError(t, err)
		require.Equal(t, http.StatusAccepted, readAnswer(t, resp).StatusCode)
		held.Accepted(t)
		asked, listed := gmail.Requests(http.MethodPost, tokenPath), gmail.Requests(http.MethodGet, labelsPath)

		disconnect(t, api, member, account)
		held.Release(t)
		deployment.WaitForJobs(t)

		assert.Equal(t, asked, gmail.Requests(http.MethodPost, tokenPath), "the token was kept")
		assert.Equal(t, listed, gmail.Requests(http.MethodGet, labelsPath))
	})

	// An account disconnected while Google answers its refresh gets no
	// token, so its job reads nothing more from the mailbox: neither where
	// it stands, which the schedule asks first, nor its changes. The member
	// connects again first, before the clock passes the ID token's hour.
	t.Run("disconnected meanwhile", func(t *testing.T) {
		require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", "alex@example.com"))
		deployment.WaitForJobs(t)
		account := listAccounts(t, api, member)[0].ID
		deployment.Clock.Advance(time.Hour)
		held := gmail.Hold(t, http.MethodPost, tokenPath)
		_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
		require.NoError(t, err)
		held.Accepted(t)
		reads := gmail.Requests(http.MethodGet, profilePath) + gmail.Requests(http.MethodGet, historyPath)

		disconnect(t, api, member, account)
		held.Release(t)
		deployment.WaitForJobs(t)

		assert.Equal(t, reads, gmail.Requests(http.MethodGet, profilePath)+gmail.Requests(http.MethodGet, historyPath))
	})
}

// A full sync whose member is deactivated while Gmail answers its read of
// a page copies that page, read while the account could sync, and then
// asks Gmail nothing more: the next page's token is refused, and the sync
// goes back to waiting.
func TestConnectedAccountDeactivatedDuringSync(t *testing.T) {
	t.Parallel()

	// Given a member's first full sync of two pages, its read of the first
	// held. The messages are dated newest first, so the last is the second
	// page's.
	const alex = "alex@example.com"
	seed := googleemulator.Seed{Users: []googleemulator.User{{Email: alex, Name: "Alex"}}}
	for i := range listPage + 1 {
		seed.Messages = append(seed.Messages, googleemulator.Message{
			ID: fmt.Sprintf("m%03d", i), Mailbox: alex, From: "blair@example.com", Subject: fmt.Sprintf("Message %d", i),
			Received: microtime.Now().Add(-time.Duration(i) * time.Minute),
		})
	}
	secondPage := messagesPath + "/" + seed.Messages[listPage].ID
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member, admin := deployment.Member(t), deployment.Admin(t)
	held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath)
	account := connectGmail(t, deployment, api, member)
	held.Accepted(t)

	// When an administrator deactivates the member, and Gmail's answer
	// arrives.
	deactivated := post(t, admin, api.URL.JoinPath("/api/v0/members", strconv.FormatInt(memberID(t, deployment, servertest.MemberEmail), 10), "deactivate").String(), "")
	listed := deployment.Gmail.Requests(http.MethodGet, messagesPath)
	held.Release(t)
	status := waitForSyncEnd(t, deployment, account, "running")

	// Then the first page is copied, no page is listed after it, and the
	// sync waits. Any other ending, e.g. a failure, fails the test.
	require.Equal(t, http.StatusOK, deactivated.StatusCode)
	assert.Equal(t, listed, deployment.Gmail.Requests(http.MethodGet, messagesPath), "no second page listed")
	assert.Zero(t, deployment.Gmail.Requests(http.MethodGet, secondPage), "no second page fetched")
	assert.Equal(t, listPage, messageCount(t, deployment, account))
	assert.Equal(t, "waiting", status)
}
