package apitests

import (
	"bytes"
	"encoding/json"
	"io"
	"maps"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server/servertest"
)

// A member joins at the deployment clock's time: one who registers after the
// clock moved joins then, and the template's accounts joined a minute
// before the test's start, by the template's clock.
func TestMembersJoinedAt(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	template := deployment.Clock.Now().Add(-time.Minute)
	deployment.Clock.Advance(30 * time.Minute)

	register(t, deployment, api, admin, "kate@example.org")

	var members struct {
		Data struct {
			Members []struct {
				Email    string
				JoinedAt time.Time `json:"joinedAt"`
			}
		}
	}
	getJSON(t, admin, api.URL.JoinPath("/api/v0/members").String(), http.StatusOK, &members)
	joined := map[string]time.Time{}
	for _, m := range members.Data.Members {
		joined[m.Email] = m.JoinedAt
	}
	assert.Equal(t, map[string]time.Time{
		servertest.AdminEmail:  template,
		servertest.MemberEmail: template,
		"kate@example.org":     deployment.Clock.Now(),
	}, joined)
}

// The list holds every account, oldest first and then by ID, with when a
// deactivated one was deactivated, whether a confirmed authenticator
// protects it, and what an administrator can ask of it: both actions of a
// member, deactivated or not, and none of an administrator.
func TestMembersList(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	template := deployment.Clock.Now().Add(-time.Minute)
	earlier := template.Add(-time.Hour)
	deactivated := deployment.Clock.Now().Add(-time.Second)

	// Given two members who joined together, before the template's
	// accounts. The deactivation writes the lower ID's row again, after the
	// higher one's, so the rows do not already lie in the list's order.
	lower, higher := insertUser(t, deployment, "lower@example.org", "member"), insertUser(t, deployment, "higher@example.org", "member")
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET created_at = $1 WHERE id IN ($2, $3)", earlier, lower, higher)
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(), "UPDATE users SET deactivated_at = $1 WHERE id = $2", deactivated, lower)
	require.NoError(t, err)
	// And the template's member, who started to set up an authenticator.
	member := memberID(t, deployment, servertest.MemberEmail)
	_, err = deployment.DB.Exec(t.Context(),
		"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at) VALUES ($1, '1', 'ciphertext', NULL, $2)", member, template)
	require.NoError(t, err)

	// TestWithUsers holds the role and whether the email is verified.
	type account struct {
		ID             int64
		Email          string
		JoinedAt       time.Time  `json:"joinedAt"`
		TOTPEnabled    bool       `json:"totpEnabled"`
		DeactivatedAt  *time.Time `json:"deactivatedAt"`
		AllowedActions []string   `json:"allowedActions"`
	}
	var list struct{ Data struct{ Members []account } }
	getJSON(t, admin, api.URL.JoinPath("/api/v0/members").String(), http.StatusOK, &list)

	both := []string{"deactivate", "reactivate"}
	assert.Equal(t, []account{
		{ID: lower, Email: "lower@example.org", JoinedAt: earlier, DeactivatedAt: &deactivated, AllowedActions: both},
		{ID: higher, Email: "higher@example.org", JoinedAt: earlier, AllowedActions: both},
		// An empty list, which null is not.
		{ID: adminID(t, deployment), Email: servertest.AdminEmail, JoinedAt: template, TOTPEnabled: true, AllowedActions: []string{}},
		{ID: member, Email: servertest.MemberEmail, JoinedAt: template, AllowedActions: both},
	}, list.Data.Members)
}

// A list that cannot be read fails as a server error, never as an empty
// list.
func TestMembersListFails(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	// Only the member queries read when an account joined.
	_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE users RENAME COLUMN created_at TO created_at_gone")
	require.NoError(t, err)

	request := jsonRequest(t, http.MethodGet, api.URL.JoinPath("/api/v0/members").String(), "")
	status, body := sendRequest(t, admin, servertest.ExpectStatus(request, http.StatusInternalServerError))

	assert.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
}

// A deactivation ends what would let the member back in without their
// password, keeps their credentials and what counts guesses at them, and
// touches no other account.
func TestMembersDeactivate(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin, member := deployment.Admin(t), deployment.Member(t)
	id := memberID(t, deployment, servertest.MemberEmail)
	// Less than the hour after which a request writes its session's last
	// use, so the administrator's rows stay as they are.
	deployment.Clock.Advance(30 * time.Minute)

	// Given a member with an authenticator, unfinished sign-ins and emailed
	// links for every account, and as many wrong passwords as one email may
	// have from one client (session's pairLimit).
	saveSignInRows(t, deployment)
	const pairFailures = 5
	for range pairFailures {
		status, body := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, "a wrong password")
		require.Equal(t, http.StatusUnauthorized, status, "body: %s", body)
	}
	listed := listedMemberOf(t, api, admin, id)
	memberBefore, adminBefore := accountRows(t, deployment.DB, id), accountRows(t, deployment.DB, adminID(t, deployment))
	for table, rows := range memberBefore {
		require.NotEqual(t, noRows, rows, "the member has no row in %s to check", table)
	}

	// When the administrator deactivates the member.
	at := deployment.Clock.Now()
	status, body := changeMember(t, api, admin, id, "deactivate")
	require.Equal(t, http.StatusOK, status, "body: %s", body)

	t.Run("answers the member as saved", func(t *testing.T) {
		want := listed
		want.DeactivatedAt = &at
		assert.Equal(t, want, changedMemberOf(t, body))
		assert.Equal(t, want, listedMemberOf(t, api, admin, id))
	})

	t.Run("ends sessions, sign-ins and links alone", func(t *testing.T) {
		want := maps.Clone(memberBefore)
		for _, table := range []string{"sessions", "sign_in_challenges", "email_verification_links", "password_reset_links"} {
			want[table] = noRows
		}
		got := accountRows(t, deployment.DB, id)
		// The status is the one change to the account's own row: the answer
		// shows the rest of it, and the sign-in below that the password stays.
		delete(want, "users")
		delete(got, "users")
		assert.Equal(t, want, got)
		assert.Equal(t, adminBefore, accountRows(t, deployment.DB, adminID(t, deployment)), "another account")

		resp, err := member.Get(api.URL.JoinPath("/api/v0/sessions/current").String())
		require.NoError(t, err)
		assert.Equal(t, http.StatusUnauthorized, readAnswer(t, resp).StatusCode)
	})

	t.Run("records who did it", func(t *testing.T) {
		assert.Equal(t, []statusEvent{{"member-deactivated", adminID(t, deployment), id, at}}, statusEvents(t, deployment))
	})

	t.Run("changes nothing when repeated", func(t *testing.T) {
		before := accountRows(t, deployment.DB, id)
		deployment.Clock.Advance(time.Minute)

		status, again := changeMember(t, api, admin, id, "deactivate")

		require.Equal(t, http.StatusOK, status, "body: %s", again)
		assert.JSONEq(t, string(body), string(again))
		assert.Equal(t, before, accountRows(t, deployment.DB, id))
		assert.Len(t, statusEvents(t, deployment), 1)
	})

	t.Run("refuses the sign-in", func(t *testing.T) {
		signIn := func(password string) (int, string) {
			status, body := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, password)
			typ, _ := problemOf(t, body)
			return status, typ
		}

		// The wrong passwords from before the deactivation still count.
		status, typ := signIn(servertest.MemberPassword)
		assert.Equal(t, http.StatusTooManyRequests, status)
		assert.Equal(t, "/api/v0/problems/sign-in-throttled", typ)

		// Once they are too old to count, only the right password learns
		// that the account is deactivated.
		deployment.Clock.Advance(15*time.Minute + time.Second)
		status, typ = signIn("a wrong password")
		assert.Equal(t, http.StatusUnauthorized, status)
		assert.Equal(t, "/api/v0/problems/invalid-credentials", typ)
		status, typ = signIn(servertest.MemberPassword)
		assert.Equal(t, http.StatusForbidden, status)
		assert.Equal(t, "/api/v0/problems/account-deactivated", typ)
	})
}

// A reactivated member signs in with the password they had, and
// reactivating them again changes nothing.
func TestMembersReactivate(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	id := memberID(t, deployment, servertest.MemberEmail)
	// Given a member with an unverified email who started to set up an
	// authenticator, neither of which the list counts.
	_, err := deployment.DB.Exec(t.Context(), "UPDATE users SET email_verified_at = NULL WHERE id = $1", id)
	require.NoError(t, err)
	_, err = deployment.DB.Exec(t.Context(),
		"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at) VALUES ($1, '1', 'ciphertext', NULL, $2)", id, deployment.Clock.Now())
	require.NoError(t, err)
	listed := listedMemberOf(t, api, admin, id)

	// And deactivated ten minutes ago.
	deactivatedAt := deployment.Clock.Now()
	status, body := changeMember(t, api, admin, id, "deactivate")
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	deployment.Clock.Advance(10 * time.Minute)

	// And, since then, a failed sign-in, and the rows only a direct write to
	// the database can save for a deactivated account.
	status, failed := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, "a wrong password")
	require.Equal(t, http.StatusUnauthorized, status, "body: %s", failed)
	now := deployment.Clock.Now()
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO sign_in_challenges (token_hash, user_id, expires_at) VALUES (decode('00', 'hex'), $1, $2)", []any{id, now.Add(5 * time.Minute)}},
		{"INSERT INTO email_verification_links (token_hash, user_id, email, created_at, expires_at) VALUES (decode('00', 'hex'), $1, $2, $3, $4)", []any{id, servertest.MemberEmail, now, now.Add(24 * time.Hour)}},
		{"INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at) VALUES (decode('00', 'hex'), $1, $2, $3, $4)", []any{id, servertest.MemberEmail, now, now.Add(time.Hour)}},
		{"INSERT INTO totp_attempts (user_id, created_at) VALUES ($1, $2)", []any{id, now}},
		{"INSERT INTO totp_backup_codes (user_id, code_hash) VALUES ($1, 'backup code hash')", []any{id}},
	} {
		_, err = deployment.DB.Exec(t.Context(), statement.sql, statement.args...)
		require.NoError(t, err, statement.sql)
	}
	kept := accountRows(t, deployment.DB, id)
	for table, rows := range kept {
		if table != "users" && table != "sessions" {
			require.NotEqual(t, noRows, rows, "the member has no row in %s to keep", table)
		}
	}

	// When the administrator reactivates them.
	reactivatedAt := deployment.Clock.Now()
	status, body = changeMember(t, api, admin, id, "reactivate")
	require.Equal(t, http.StatusOK, status, "body: %s", body)

	// Then the status is the one change to the account.
	got := accountRows(t, deployment.DB, id)
	delete(kept, "users")
	delete(got, "users")
	assert.Equal(t, kept, got)

	// And they are as before, the log says who did it, and they sign in.
	events := []statusEvent{
		{"member-deactivated", adminID(t, deployment), id, deactivatedAt},
		{"member-reactivated", adminID(t, deployment), id, reactivatedAt},
	}
	assert.Equal(t, listed, changedMemberOf(t, body))
	assert.Equal(t, listed, listedMemberOf(t, api, admin, id))
	assert.Equal(t, events, statusEvents(t, deployment))
	status, signedIn := postSignIn(t, api, servertest.NewClient(t), servertest.MemberEmail, servertest.MemberPassword)
	assert.Equal(t, http.StatusCreated, status, "body: %s", signedIn)

	// And a second reactivation changes nothing, the new session included.
	before := accountRows(t, deployment.DB, id)
	deployment.Clock.Advance(time.Minute)
	status, again := changeMember(t, api, admin, id, "reactivate")
	require.Equal(t, http.StatusOK, status, "body: %s", again)
	assert.JSONEq(t, string(body), string(again))
	assert.Equal(t, before, accountRows(t, deployment.DB, id))
	assert.Equal(t, events, statusEvents(t, deployment))
}

// Neither change applies to an administrator, the signed-in one included,
// to an unknown account, or to an ID that is no positive whole number, and
// a refused change saves nothing.
func TestMembersChangeRefused(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	self, other := adminID(t, deployment), insertUser(t, deployment, "other-admin@example.org", "admin")
	selfBefore, otherBefore := accountRows(t, deployment.DB, self), accountRows(t, deployment.DB, other)

	for _, c := range []struct {
		name, id      string
		status        int
		typ, location string
	}{
		{"the signed-in administrator", strconv.FormatInt(self, 10), http.StatusConflict, "member-is-administrator", ""},
		{"another administrator", strconv.FormatInt(other, 10), http.StatusConflict, "member-is-administrator", ""},
		{"an unknown ID", strconv.FormatInt(other+1, 10), http.StatusNotFound, "member-not-found", ""},
		{"zero", "0", http.StatusUnprocessableEntity, "validation-error", "path.id"},
		{"no number", "seven", http.StatusUnprocessableEntity, "validation-error", "path.id"},
	} {
		for _, action := range []string{"deactivate", "reactivate"} {
			t.Run(action+" "+c.name, func(t *testing.T) {
				status, body := sendJSON(t, admin, http.MethodPost, api.URL.JoinPath("/api/v0/members", c.id, action).String(), "")

				require.Equal(t, c.status, status, "body: %s", body)
				typ, location := problemOf(t, body)
				assert.Equal(t, "/api/v0/problems/"+c.typ, typ)
				assert.Equal(t, c.location, location)
			})
		}
	}

	assert.Equal(t, selfBefore, accountRows(t, deployment.DB, self))
	assert.Equal(t, otherBefore, accountRows(t, deployment.DB, other))
	assert.Empty(t, statusEvents(t, deployment))
}

// A change waits for another that holds the member's row, and then decides
// from what that one left.
func TestMembersChangeWaits(t *testing.T) {
	t.Parallel()

	// A member promoted meanwhile is an administrator, whom no one can
	// deactivate.
	t.Run("promoted meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		id := memberID(t, deployment, servertest.MemberEmail)
		holder := takeLocks(t, deployment, "SELECT id FROM users WHERE id = $1 FOR UPDATE", id)

		var got awayAnswer
		changed := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, deployment.Admin(t), changeRequest(t, api, id, "deactivate")),
			"the deactivation did not wait for the member's row")
		_, err := holder.Exec(t.Context(), "UPDATE users SET role = 'admin' WHERE id = $1", id)
		require.NoError(t, err)
		promoted := accountRows(t, holder, id)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, changed, "the deactivation did not end"))

		require.Equal(t, http.StatusConflict, got.status, "body: %s", got.body)
		typ, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/member-is-administrator", typ)
		assert.Equal(t, promoted, accountRows(t, deployment.DB, id))
		assert.Empty(t, statusEvents(t, deployment))
	})

	// The second of two deactivations finds the member deactivated, so it
	// answers the same and records no event.
	t.Run("two at once", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		id := memberID(t, deployment, servertest.MemberEmail)
		holder := takeLocks(t, deployment, "SELECT id FROM users WHERE id = $1 FOR UPDATE", id)

		got := make([]awayAnswer, 2)
		var changes []<-chan error
		for i := range got {
			changes = append(changes, postgrestest.Blocked(t, deployment.DB,
				sendInto(&got[i], deployment.Admin(t), changeRequest(t, api, id, "deactivate")),
				"deactivation %d did not wait for the member's row", i))
		}
		require.NoError(t, holder.Rollback(t.Context()))
		for _, changed := range changes {
			require.NoError(t, postgrestest.Receive(t, changed, "a deactivation did not end"))
		}

		require.Equal(t, []int{http.StatusOK, http.StatusOK}, []int{got[0].status, got[1].status})
		assert.JSONEq(t, string(got[0].body), string(got[1].body))
		assert.Len(t, statusEvents(t, deployment), 1)
	})

	// The answer shows an authenticator confirmed while the deactivation
	// waited.
	t.Run("factor confirmed meanwhile", func(t *testing.T) {
		t.Parallel()
		deployment := servertest.NewDeployment(t, servertest.Options{})
		api := deployment.StartCopy(t, servertest.CopyOptions{})
		id := memberID(t, deployment, servertest.MemberEmail)
		holder := takeLocks(t, deployment, "SELECT id FROM users WHERE id = $1 FOR UPDATE", id)

		var got awayAnswer
		changed := postgrestest.Blocked(t, deployment.DB,
			sendInto(&got, deployment.Admin(t), changeRequest(t, api, id, "deactivate")),
			"the deactivation did not wait for the member's row")
		_, err := holder.Exec(t.Context(),
			"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at) VALUES ($1, '1', 'ciphertext', $2, $2)", id, deployment.Clock.Now())
		require.NoError(t, err)
		require.NoError(t, holder.Commit(t.Context()))
		require.NoError(t, postgrestest.Receive(t, changed, "the deactivation did not end"))

		require.Equal(t, http.StatusOK, got.status, "body: %s", got.body)
		assert.True(t, changedMemberOf(t, got.body).TOTPEnabled)
	})
}

// A deactivation that fails at its last write, or only at its commit,
// saves nothing, and its answer does not say why.
func TestMembersChangeRollsBack(t *testing.T) {
	t.Parallel()
	for _, c := range []struct{ name, trigger string }{
		{"reset links not deleted", "CREATE TRIGGER refuse_write BEFORE DELETE ON password_reset_links FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
		{"commit refused", "CREATE CONSTRAINT TRIGGER refuse_write AFTER DELETE ON password_reset_links DEFERRABLE INITIALLY DEFERRED FOR EACH ROW EXECUTE FUNCTION refuse_write()"},
	} {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()
			deployment := servertest.NewDeployment(t, servertest.Options{})
			api := deployment.StartCopy(t, servertest.CopyOptions{})
			admin, member := deployment.Admin(t), deployment.Member(t)
			id := memberID(t, deployment, servertest.MemberEmail)
			saveSignInRows(t, deployment)
			_, err := deployment.DB.Exec(t.Context(), `
				CREATE FUNCTION refuse_write() RETURNS trigger LANGUAGE plpgsql AS
				$$ BEGIN RAISE EXCEPTION 'write refused'; END $$;`+c.trigger)
			require.NoError(t, err)
			before := accountRows(t, deployment.DB, id)
			for _, table := range []string{"sessions", "sign_in_challenges", "email_verification_links", "password_reset_links"} {
				require.NotEqual(t, noRows, before[table], "the member has no row in %s to keep", table)
			}

			status, body := sendRequest(t, admin, servertest.ExpectStatus(changeRequest(t, api, id, "deactivate"), http.StatusInternalServerError))

			require.Equal(t, http.StatusInternalServerError, status, "body: %s", body)
			assert.NotContains(t, string(body), "write refused", "the cause stays in the log")
			assert.Equal(t, before, accountRows(t, deployment.DB, id))
			assert.Empty(t, statusEvents(t, deployment))
			resp, err := member.Get(api.URL.JoinPath("/api/v0/sessions/current").String())
			require.NoError(t, err)
			assert.Equal(t, http.StatusOK, readAnswer(t, resp).StatusCode, "the member is still signed in")
		})
	}
}

// listedMember is an account as the member list and a status change answer
// it.
type listedMember struct {
	ID             int64
	Email          string
	Role           string
	JoinedAt       time.Time  `json:"joinedAt"`
	EmailVerified  bool       `json:"emailVerified"`
	TOTPEnabled    bool       `json:"totpEnabled"`
	DeactivatedAt  *time.Time `json:"deactivatedAt"`
	AllowedActions []string   `json:"allowedActions"`
}

// listedMemberOf returns the account with id in the member list api answers
// admin.
func listedMemberOf(t *testing.T, api *servertest.Copy, admin *http.Client, id int64) listedMember {
	t.Helper()
	var list struct {
		Data struct{ Members []listedMember }
	}
	getJSON(t, admin, api.URL.JoinPath("/api/v0/members").String(), http.StatusOK, &list)
	i := slices.IndexFunc(list.Data.Members, func(m listedMember) bool { return m.ID == id })
	require.GreaterOrEqual(t, i, 0, "the list has no account %d", id)
	return list.Data.Members[i]
}

// changedMemberOf returns the member body holds, a status change's answer.
func changedMemberOf(t *testing.T, body []byte) listedMember {
	t.Helper()
	var answer struct{ Data struct{ Member listedMember } }
	require.NoError(t, json.Unmarshal(body, &answer), "body: %s", body)
	return answer.Data.Member
}

// changeRequest returns a request to api to deactivate or reactivate, as
// action says, the account with id.
func changeRequest(t *testing.T, api *servertest.Copy, id int64, action string) *http.Request {
	t.Helper()
	return jsonRequest(t, http.MethodPost, api.URL.JoinPath("/api/v0/members", strconv.FormatInt(id, 10), action).String(), "")
}

// changeMember sends [changeRequest]'s request as client and returns the
// answer's status and body.
func changeMember(t *testing.T, api *servertest.Copy, client *http.Client, id int64, action string) (int, []byte) {
	t.Helper()
	return sendRequest(t, client, changeRequest(t, api, id, action))
}

// sendInto returns an operation for [postgrestest.Blocked] that sends
// request with client and keeps the answer in got, to read once the
// operation ended.
func sendInto(got *awayAnswer, client *http.Client, request *http.Request) func() error {
	return func() error {
		*got = <-sendAway(client, request)
		return got.err
	}
}

// saveSignInRows saves, at the deployment's time, what no request of these
// tests makes: for the template's member a confirmed authenticator with a
// backup code and an attempt at a code, and for every account an
// unfinished sign-in, an email verification link, and a password reset
// link.
func saveSignInRows(t *testing.T, deployment *servertest.Deployment) {
	t.Helper()
	now, member := deployment.Clock.Now(), memberID(t, deployment, servertest.MemberEmail)
	for _, statement := range []struct {
		sql  string
		args []any
	}{
		{"INSERT INTO user_totp (user_id, key_id, secret_ciphertext, confirmed_at, started_at) VALUES ($1, '1', 'ciphertext', $2, $2)", []any{member, now}},
		{"INSERT INTO totp_backup_codes (user_id, code_hash) VALUES ($1, 'backup code hash')", []any{member}},
		{"INSERT INTO totp_attempts (user_id, created_at) VALUES ($1, $2)", []any{member, now}},
		{`INSERT INTO sign_in_challenges (token_hash, user_id, expires_at)
			SELECT decode(md5(email), 'hex'), id, $1::timestamptz + interval '5 minutes' FROM users`, []any{now}},
		{`INSERT INTO email_verification_links (token_hash, user_id, email, created_at, expires_at)
			SELECT decode(md5(email), 'hex'), id, email, $1::timestamptz, $1::timestamptz + interval '1 day' FROM users`, []any{now}},
		{`INSERT INTO password_reset_links (token_hash, user_id, email, created_at, expires_at)
			SELECT decode(md5(email), 'hex'), id, email, $1::timestamptz, $1::timestamptz + interval '1 hour' FROM users`, []any{now}},
	} {
		_, err := deployment.DB.Exec(t.Context(), statement.sql, statement.args...)
		require.NoError(t, err, statement.sql)
	}
}

// noRows is what [accountRows] returns for a table without a row about the
// account.
const noRows = "[]"

// accountRows returns, as JSON by table, the rows db holds about the
// account with id in every table its status, its credentials and its
// sign-ins are kept in.
func accountRows(t *testing.T, db postgrestest.Querier, id int64) map[string]string {
	t.Helper()
	rows := map[string]string{}
	for table, condition := range map[string]string{
		"users":                    "id = $1",
		"user_totp":                "user_id = $1",
		"totp_backup_codes":        "user_id = $1",
		"totp_attempts":            "user_id = $1",
		"sessions":                 "user_id = $1",
		"sign_in_challenges":       "user_id = $1",
		"sign_in_attempts":         "email = (SELECT email FROM users WHERE id = $1)",
		"email_verification_links": "user_id = $1",
		"password_reset_links":     "user_id = $1",
	} {
		var saved string
		require.NoError(t, db.QueryRow(t.Context(),
			"SELECT coalesce(jsonb_agg(to_jsonb(r) ORDER BY to_jsonb(r)), '[]')::text FROM "+table+" r WHERE "+condition, id).Scan(&saved))
		rows[table] = saved
	}
	return rows
}

// statusEvent is an audit event a deactivation or a reactivation records:
// its action, the IDs of who did it and to whom, and when.
type statusEvent struct {
	Action        string
	Actor, Target int64
	At            time.Time
}

// statusEvents returns the deployment's audit events of deactivations and
// reactivations, in the order they were recorded.
func statusEvents(t *testing.T, deployment *servertest.Deployment) []statusEvent {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), `SELECT action, actor_user_id, target_user_id, occurred_at FROM audit_events
		WHERE action IN ('member-deactivated', 'member-reactivated') ORDER BY id`)
	require.NoError(t, err)
	events, err := pgx.CollectRows(rows, pgx.RowToStructByPos[statusEvent])
	require.NoError(t, err)
	for i := range events {
		events[i].At = events[i].At.UTC()
	}
	return events
}

// register makes a member with email through a registration link on api,
// as a visitor does: admin opens registration on a tested mail server of
// the test's own, which receives the link.
func register(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, admin *http.Client, email string) {
	t.Helper()
	mailServer := useMailServer(t, api, admin)
	resp := post(t, admin, api.URL.JoinPath("/api/v0/system-email/test-message").String(), `{"recipient":"`+servertest.AdminEmail+`"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp = put(t, admin, api.URL.JoinPath("/api/v0/registration/settings").String(), `{"open":true}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp = post(t, deployment.Client, api.URL.JoinPath("/api/v0/registration/links").String(), `{"email":"`+email+`"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// The link is the last message's; its secret follows #secret=.
	messages := mailServer.Messages()
	require.NotEmpty(t, messages)
	message, err := mail.ReadMessage(bytes.NewReader(messages[len(messages)-1].Data))
	require.NoError(t, err)
	body, err := io.ReadAll(quotedprintable.NewReader(message.Body))
	require.NoError(t, err)
	_, after, found := strings.Cut(string(body), "/register/complete#secret=")
	require.True(t, found, "the registration message has no link: %s", body)
	secret, _, _ := strings.Cut(after, "\n")

	resp = post(t, deployment.Client, api.URL.JoinPath("/api/v0/registration/links/redeem").String(),
		`{"secret":"`+strings.TrimSpace(secret)+`","email":"`+email+`","password":"kate's test password"}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
}
