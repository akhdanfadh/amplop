package apitests

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/session"
	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// The list holds the account's live sessions, newest sign-in first, each
// with the browser and address it was started from, where known, and which
// one is asking, the most an account keeps, and how far a last use can be
// behind. It leaves out expired ones, without deleting them.
func TestSessionList(t *testing.T) {
	t.Parallel()
	// Given a member with a session saved without details, one from a
	// phone, used since, expired ones, and the one that asks; and an
	// administrator with a session.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := memberID(t, deployment, servertest.MemberEmail)
	_, err := deployment.DB.Exec(t.Context(), "DELETE FROM transient.sessions WHERE user_id = $1", member)
	require.NoError(t, err)
	unknownAt := deployment.Clock.Now()
	_, err = deployment.DB.Exec(t.Context(),
		"INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at) VALUES (sha256('any'), $1, $2, $2, $3)",
		member, unknownAt, unknownAt.AddDate(0, 0, 30))
	require.NoError(t, err)
	deployment.Clock.Advance(time.Hour)
	phoneAt := deployment.Clock.Now()
	phone, _ := signInAs(t, api, servertest.MemberEmail, "Mozilla/5.0 (iPhone; CPU iPhone OS 18_0 like Mac OS X) AppleWebKit/605.1.15 (KHTML, like Gecko) Version/18.0 Mobile/15E148 Safari/604.1")
	deployment.Clock.Advance(2 * time.Hour)
	phoneUsedAt := deployment.Clock.Now()
	status, body := sendRequest(t, phone, currentRequest(t, api, http.MethodGet))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	deployment.Clock.Advance(time.Hour)
	currentAt := deployment.Clock.Now()
	current, _ := signInAs(t, api, servertest.MemberEmail, "Mozilla/5.0 (X11; Linux x86_64; rv:131.0) Gecko/20100101 Firefox/131.0")
	saveExpiredSessions(t, deployment, member)

	// When the member lists their sessions.
	got := listSessions(t, api, current)

	// Then the live ones are listed.
	ids := sessionIDs(t, deployment, member)
	assert.Equal(t, []listedSession{
		{ID: ids[currentAt], Browser: "Firefox", OS: "Linux", SignedInAt: currentAt, LastActiveAt: currentAt, SignedInFrom: "127.0.0.1", Current: true},
		{ID: ids[phoneAt], Browser: "Safari", OS: "iOS", SignedInAt: phoneAt, LastActiveAt: phoneUsedAt, SignedInFrom: "127.0.0.1"},
		{ID: ids[unknownAt], SignedInAt: unknownAt, LastActiveAt: unknownAt},
	}, got.Sessions)
	assert.Equal(t, session.MaxSessions, got.MaxSessions)
	assert.Equal(t, session.TouchInterval, time.Duration(got.LastActiveDelaySeconds)*time.Second)
	assert.Equal(t, 3+expiredSessions, rowsOf(t, deployment, "transient.sessions", member), "a list deletes nothing")
}

// A saved session whose secret's hash is damaged fails the list as a server
// error that says so in the log.
func TestSessionListDamagedHash(t *testing.T) {
	t.Parallel()
	// Given a signed-in member with a session whose hash is no SHA-256.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	_, err := deployment.DB.Exec(t.Context(),
		"INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at) VALUES (decode('01', 'hex'), $1, $2, $2, $3)",
		memberID(t, deployment, servertest.MemberEmail), deployment.Clock.Now(), deployment.Clock.Now().Add(time.Hour))
	require.NoError(t, err)

	// When they list their sessions.
	request := servertest.ExpectStatus(jsonRequest(t, http.MethodGet, api.URL.JoinPath("/api/v0/sessions").String(), ""), http.StatusInternalServerError)
	status, body := sendRequest(t, deployment.Member(t), request)

	// Then the log names the fault.
	assert.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
	assert.Contains(t, deployment.Logs(), `err="invalid stored session hash"`)
}

// Ending a session of the account by its ID signs that browser out, and
// changes nothing for the one that asks.
func TestSessionEnd(t *testing.T) {
	t.Parallel()

	t.Run("another live session", func(t *testing.T) {
		t.Parallel()
		// Given a member signed in from two browsers.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		member := memberID(t, deployment, servertest.MemberEmail)
		current := deployment.Member(t)
		deployment.Clock.Advance(time.Minute)
		other, _ := signInAs(t, api, servertest.MemberEmail, "")
		id := sessionIDs(t, deployment, member)[deployment.Clock.Now()].String()

		// When one ends the other's session.
		got := answerOf(t, current, endRequest(t, api, id))

		// Then the other browser is signed out, and this one is not.
		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.JSONEq(t, `{"data":{"ended":1}}`, string(got.body))
		assert.Empty(t, got.header.Values("Set-Cookie"))
		assertSessionRefused(t, answerOf(t, other, currentRequest(t, api, http.MethodGet)))
		status, body := sendRequest(t, current, currentRequest(t, api, http.MethodGet))
		assert.Equal(t, http.StatusOK, status, "body: %s", body)

		// And ending it again finds nothing.
		status, body = sendRequest(t, current, endRequest(t, api, id))
		assert.Equal(t, http.StatusNotFound, status, "body: %s", body)
	})

	for _, c := range []struct {
		name string
		// id returns the ID to end.
		id      func(t *testing.T, deployment *servertest.Deployment, member int64) string
		status  int
		problem string
		// deleted is how many of the deployment's sessions go.
		deleted int
	}{
		{"an unknown one", func(*testing.T, *servertest.Deployment, int64) string { return uuid.New().String() },
			http.StatusNotFound, "/api/v0/problems/session-not-found", 0},
		{"another member's", func(t *testing.T, deployment *servertest.Deployment, _ int64) string {
			return onlySessionID(t, deployment, adminID(t, deployment))
		}, http.StatusNotFound, "/api/v0/problems/session-not-found", 0},
		{"an expired one", func(t *testing.T, deployment *servertest.Deployment, member int64) string {
			now := deployment.Clock.Now()
			_, err := deployment.DB.Exec(t.Context(),
				"INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at) VALUES (sha256('any'), $1, $2, $2, $3)",
				member, now.Add(-time.Hour), now)
			require.NoError(t, err)
			return sessionIDs(t, deployment, member)[now.Add(-time.Hour)].String()
		}, http.StatusNotFound, "/api/v0/problems/session-not-found", 1},
		{"the current one", func(t *testing.T, deployment *servertest.Deployment, member int64) string {
			return onlySessionID(t, deployment, member)
		}, http.StatusConflict, "/api/v0/problems/session-is-current", 0},
	} {
		t.Run(c.name+" is refused", func(t *testing.T) {
			t.Parallel()
			// Given a signed-in member and the ID of c.name.
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			client := deployment.Member(t)
			id := c.id(t, deployment, memberID(t, deployment, servertest.MemberEmail))
			before := countRows(t, deployment, "transient.sessions")

			// When they end it.
			got := answerOf(t, client, endRequest(t, api, id))

			// Then it is refused, and they stay signed in.
			require.Equal(t, c.status, got.status, "body: %s", got.body)
			typ, _ := problemOf(t, got.body)
			assert.Equal(t, c.problem, typ)
			assert.Equal(t, before-c.deleted, countRows(t, deployment, "transient.sessions"))
			status, body := sendRequest(t, client, currentRequest(t, api, http.MethodGet))
			assert.Equal(t, http.StatusOK, status, "body: %s", body)
		})
	}

	t.Run("text that is no ID is refused as input", func(t *testing.T) {
		t.Parallel()
		// Given a signed-in member.
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		client := deployment.Member(t)

		// totp is a path of the contract, but not to delete.
		for _, id := range []string{"not-an-id", "totp", "0b7f3a52"} {
			// When they end what is no session's ID.
			status, body := sendRequest(t, client, endRequest(t, api, id))

			// Then it is refused without being repeated.
			require.Equal(t, http.StatusUnprocessableEntity, status, "body: %s", body)
			_, location := problemOf(t, body)
			assert.Equal(t, "path.id", location)
			assert.NotContains(t, string(body), id)
		}
	})
}

// Ending the other sessions keeps the one that asks and every other
// account's, and counts the live ones it ended: expired ones are deleted
// too, but had ended already.
func TestSessionEndOthers(t *testing.T) {
	t.Parallel()
	// Given a member signed in from three browsers, with expired sessions,
	// and an administrator with a session.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := memberID(t, deployment, servertest.MemberEmail)
	current := deployment.Member(t)
	kept := onlySessionID(t, deployment, member)
	first, _ := signInAs(t, api, servertest.MemberEmail, "")
	second, _ := signInAs(t, api, servertest.MemberEmail, "")
	saveExpiredSessions(t, deployment, member)

	// When they end the others from one.
	got := answerOf(t, current, endRequest(t, api, "others"))

	// Then only that one is left to them, and the administrator keeps
	// theirs.
	require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
	assert.JSONEq(t, `{"data":{"ended":2}}`, string(got.body))
	assert.Empty(t, got.header.Values("Set-Cookie"))
	assert.Equal(t, kept, onlySessionID(t, deployment, member))
	assert.Equal(t, 1, rowsOf(t, deployment, "transient.sessions", adminID(t, deployment)))
	assertSessionRefused(t, answerOf(t, first, currentRequest(t, api, http.MethodGet)))
	assertSessionRefused(t, answerOf(t, second, currentRequest(t, api, http.MethodGet)))

	// And with none left, it ends none.
	status, body := sendRequest(t, current, endRequest(t, api, "others"))
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	assert.JSONEq(t, `{"data":{"ended":0}}`, string(body))
}

// Ending the other sessions waits for a change that holds the member's
// row. A session that was itself ended meanwhile ends nothing.
func TestSessionEndOthersWaitsForMember(t *testing.T) {
	t.Parallel()
	// Given a member signed in from two browsers, whose row another
	// transaction holds.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := memberID(t, deployment, servertest.MemberEmail)
	current := deployment.Member(t)
	ended := onlySessionID(t, deployment, member)
	other, _ := signInAs(t, api, servertest.MemberEmail, "")
	holder := takeLocks(t, deployment, lockAccount, member)

	// When one ends the others, and the holder ends that one meanwhile.
	var got awayAnswer
	sent := postgrestest.Blocked(t, deployment.DB, sendInto(&got, current, endRequest(t, api, "others")),
		"ending the other sessions did not wait for the member's row")
	_, err := holder.Exec(t.Context(), "DELETE FROM transient.sessions WHERE id = $1", ended)
	require.NoError(t, err)
	require.NoError(t, holder.Commit(t.Context()))
	require.NoError(t, postgrestest.Receive(t, sent, "ending the other sessions did not end"))

	// Then it is signed out, and the other session still works.
	assertSessionRefused(t, got)
	status, body := sendRequest(t, other, currentRequest(t, api, http.MethodGet))
	assert.Equal(t, http.StatusOK, status, "body: %s", body)
}

// listedSession is a session as the list gives it.
type listedSession struct {
	ID           uuid.UUID
	Browser, OS  string
	SignedInAt   time.Time `json:"signedInAt"`
	LastActiveAt time.Time `json:"lastActiveAt"`
	SignedInFrom string    `json:"signedInFrom"`
	Current      bool
}

// listedSessions is the answer of the list.
type listedSessions struct {
	Sessions               []listedSession
	MaxSessions            int `json:"maxSessions"`
	LastActiveDelaySeconds int `json:"lastActiveDelaySeconds"`
}

// listSessions returns what api lists to client.
func listSessions(t *testing.T, api *servertest.Copy, client *http.Client) listedSessions {
	t.Helper()
	status, body := sendJSON(t, client, http.MethodGet, api.URL.JoinPath("/api/v0/sessions").String(), "")
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	var listed struct {
		Data listedSessions
	}
	require.NoError(t, json.Unmarshal(body, &listed))
	return listed.Data
}

// endRequest returns a request to api to end the session with id, or every
// other session for "others".
func endRequest(t *testing.T, api *servertest.Copy, id string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodDelete, api.URL.JoinPath("/api/v0/sessions", id).String(), "")
}

// sessionIDs returns the IDs of user's saved sessions, by when each was
// signed in, which must differ for the ones a test looks up.
func sessionIDs(t *testing.T, deployment *servertest.Deployment, user int64) map[time.Time]uuid.UUID {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), "SELECT created_at, id::text FROM transient.sessions WHERE user_id = $1", user)
	require.NoError(t, err)
	defer rows.Close()
	ids := map[time.Time]uuid.UUID{}
	for rows.Next() {
		var at time.Time
		var id string
		require.NoError(t, rows.Scan(&at, &id))
		ids[at.UTC()] = uuid.MustParse(id)
	}
	require.NoError(t, rows.Err())
	return ids
}

// onlySessionID returns the ID of user's one saved session, as text.
func onlySessionID(t *testing.T, deployment *servertest.Deployment, user int64) string {
	t.Helper()
	ids := sessionIDs(t, deployment, user)
	require.Len(t, ids, 1)
	require.Equal(t, 1, rowsOf(t, deployment, "transient.sessions", user))
	for _, id := range ids {
		return id.String()
	}
	return ""
}
