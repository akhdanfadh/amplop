package apitests

import (
	"context"
	"fmt"
	"net/http"
	netmail "net/mail"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
)

// outgoingSeed is Alex's mailbox with two messages a reply answers, each in
// a thread of its own, and Blair's mailbox with one message.
var outgoingSeed = googleemulator.Seed{
	// The member's own mail app reads Gmail's Sent (gmailAs).
	Clients: []googleemulator.Client{mailApp},
	Users:   []googleemulator.User{{Email: "alex@example.com", Name: "Alex"}, {Email: "blair@example.com", Name: "Blair"}},
	Messages: []googleemulator.Message{
		{
			ID: "m1", ThreadID: "t-hello", Mailbox: "alex@example.com", From: "Blair <blair@example.com>",
			Subject: "Hello", Body: "Lunch on Friday?", MessageID: "<hello@example.net>",
		},
		{ID: "m2", Mailbox: "blair@example.com", From: "Casey <casey@example.com>", Subject: "Plans", Body: "Hi Blair"},
		// A Message-ID amplop does not write again: its left side is a
		// quoted string, not dot-atom text (msgid.Writable).
		{
			ID: "m3", ThreadID: "t-quoted", Mailbox: "alex@example.com", From: "Casey <casey@example.com>",
			Subject: "Quoted", Body: "Hi Alex", MessageID: `<"quoted"@example.net>`,
		},
	},
}

// sendPath is where Send Message saves a message.
const sendPath = outgoingMessagesPath

// syncedMessageID returns amplop's ID for the synchronized message
// providerID of account, e.g. a seed's "m1".
func syncedMessageID(t testing.TB, deployment *servertest.Deployment, account int64, providerID string) uuid.UUID {
	t.Helper()
	var id uuid.UUID
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT id FROM messages WHERE connected_account_id = $1 AND provider_message_id = $2", account, providerID).Scan(&id))
	return id
}

// repliesPath is where Reply to Message saves a reply to the synchronized
// message answered.
func repliesPath(answered uuid.UUID) string {
	return "/api/v0/messages/" + answered.String() + "/replies"
}

// replyBody returns a Reply to Message body from account to
// blair@example.com.
func replyBody(account int64) string {
	return `{"connectedAccountId":` + strconv.FormatInt(account, 10) + `,"to":["blair@example.com"],"cc":[],"bcc":[],"body":"Yes, see you then."}`
}

// A message is saved waiting, dated and answered at the clock's time with
// what was asked, then a worker sends it: Gmail's Sent holds it once, from
// the account, with its recipients, subject and body, and it reads sent.
// A new message answers no other.
func TestOutgoingMessageSend(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	deployment.Clock.Advance(30 * time.Minute)
	body := `{"connectedAccountId":` + strconv.FormatInt(account, 10) +
		`,"to":["blair@example.com"],"cc":["casey@example.com"],"bcc":["dana@example.com"],"subject":"Lunch on Friday","body":"Are you free?"}`

	status, raw := postKeyed(t, api, member, sendPath, uuid.New().String(), body)
	require.Equal(t, http.StatusCreated, status, string(raw))
	saved := outgoingOf(t, raw)
	deployment.WaitForJobs(t)
	sent := readOutgoing(t, api, member, saved.ID)
	gmailSent := sentAt(t, gmailAs(t, deployment, "alex@example.com"))

	assert.Equal(t, "waiting", saved.Status)
	assert.Equal(t, account, saved.ConnectedAccountID)
	assert.Equal(t, "alex@example.com", saved.From)
	assert.Equal(t, []string{"blair@example.com"}, saved.To)
	assert.Equal(t, []string{"casey@example.com"}, saved.Cc)
	assert.Equal(t, []string{"dana@example.com"}, saved.Bcc)
	assert.Equal(t, "Lunch on Friday", saved.Subject)
	assert.Equal(t, "Are you free?", saved.Body)
	assert.Equal(t, deployment.Clock.Now(), saved.CreatedAt)
	assert.Nil(t, saved.SentAt)
	assert.False(t, saved.Reply)
	assert.True(t, saved.Outstanding)
	assert.Empty(t, saved.AllowedActions)
	assert.Equal(t, "sent", sent.Status)
	assert.False(t, sent.Outstanding)
	assert.Empty(t, sent.AllowedActions)
	require.Len(t, gmailSent, 1)
	assert.Equal(t, []string{"alex@example.com"}, headerAddresses(t, gmailSent[0].Header, "From"))
	assert.Equal(t, []string{"blair@example.com"}, headerAddresses(t, gmailSent[0].Header, "To"))
	assert.Equal(t, []string{"casey@example.com"}, headerAddresses(t, gmailSent[0].Header, "Cc"))
	assert.Equal(t, []string{"dana@example.com"}, headerAddresses(t, gmailSent[0].Header, "Bcc"), "the sender's copy keeps Bcc")
	assert.Equal(t, "Lunch on Friday", gmailSent[0].Header.Get("Subject"))
	assert.Empty(t, gmailSent[0].Header.Get("In-Reply-To"))
	assert.Equal(t, "Are you free?", gmailSent[0].Body)
}

// headerAddresses returns the addresses of header's field key, e.g. "To".
func headerAddresses(t testing.TB, header netmail.Header, key string) []string {
	t.Helper()
	list, err := header.AddressList(key)
	require.NoError(t, err, key)
	addresses := make([]string, 0, len(list))
	for _, address := range list {
		addresses = append(addresses, address.Address)
	}
	return addresses
}

// Each input a send refuses answers 422 naming its field, another
// member's account and a key that is no UUID included, and saves and counts
// nothing.
func TestOutgoingMessageSendInvalid(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	account := connectGmail(t, deployment, api, member)
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connectedAccountsPath+"/google", "blair@example.com"))
	others := listAccounts(t, api, admin)
	require.Len(t, others, 1)
	from := func(id int64) string { return `"connectedAccountId":` + strconv.FormatInt(id, 10) }
	content := `"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Hi","body":"Hi"`
	cases := []struct {
		name, key, body, location string
	}{
		{"another member's account", "", `{` + from(others[0].ID) + `,` + content + `}`, "body.connectedAccountId"},
		{"no such account", "", `{` + from(others[0].ID+100) + `,` + content + `}`, "body.connectedAccountId"},
		{"no recipients", "", `{` + from(account) + `,"to":[],"cc":[],"bcc":[],"subject":"Hi","body":"Hi"}`, "body.to"},
		{"an address", "", `{` + from(account) + `,"to":["blair@example.com"],"cc":["casey@example.com","not an address"],"bcc":[],"subject":"Hi","body":"Hi"}`, "body.cc[1]"},
		{"a line break in the subject", "", `{` + from(account) + `,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Hi\u0007there","body":"Hi"}`, "body.subject"},
		{"a NUL in the body", "", `{` + from(account) + `,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Hi","body":"Hi\u0000"}`, "body.body"},
		{"a key that is no UUID", "lunch-on-friday", `{` + from(account) + `,` + content + `}`, "header.Idempotency-Key"},
		{"no key", "-", `{` + from(account) + `,` + content + `}`, "header.Idempotency-Key"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key := c.key
			switch key {
			case "":
				key = uuid.New().String()
			case "-":
				key = ""
			}

			status, raw := postKeyed(t, api, member, sendPath, key, c.body)

			require.Equal(t, http.StatusUnprocessableEntity, status, string(raw))
			_, location := problemOf(t, raw)
			assert.Equal(t, c.location, location)
			messages, attempts := savedSends(t, deployment)
			assert.Zero(t, messages)
			assert.Zero(t, attempts)
		})
	}
}

// A repeat of a key, quoted as the IETF draft's string or bare, returns the
// message the first request saved and saves and counts nothing more. The
// key with another subject, body, Cc, Bcc, order of recipients or account
// answers 422 idempotency-key-reused; another member's request with it is
// a request of their own.
func TestOutgoingMessageSendRepeated(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	connect := connectedAccountsPath + "/google"
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "alex@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, member, connect, "blair@example.com"))
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connect, "alex@example.com"))
	accounts := listAccounts(t, api, member)
	require.Len(t, accounts, 2)
	adminAccount := listAccounts(t, api, admin)[0].ID
	// draft returns a Send Message body; each refused one below differs from
	// lunch in one part only.
	draft := func(account int64, to, cc, bcc, subject, body string) string {
		return fmt.Sprintf(`{"connectedAccountId":%d,"to":[%s],"cc":[%s],"bcc":[%s],"subject":%q,"body":%q}`, account, to, cc, bcc, subject, body)
	}
	const blairCasey = `"blair@example.com","casey@example.com"`
	lunch := draft(accounts[0].ID, blairCasey, "", "", "Lunch", "Hi Blair")
	key := uuid.New().String()
	status, raw := postKeyed(t, api, member, sendPath, `"`+key+`"`, lunch)
	require.Equal(t, http.StatusCreated, status, string(raw))
	first := outgoingOf(t, raw)

	bareStatus, bare := postKeyed(t, api, member, sendPath, key, lunch)
	quotedStatus, quoted := postKeyed(t, api, member, sendPath, `"`+key+`"`, lunch)
	refused := map[string]string{
		"another subject":      draft(accounts[0].ID, blairCasey, "", "", "Dinner", "Hi Blair"),
		"another body":         draft(accounts[0].ID, blairCasey, "", "", "Lunch", "Hi Casey"),
		"another Cc":           draft(accounts[0].ID, blairCasey, `"dana@example.com"`, "", "Lunch", "Hi Blair"),
		"another Bcc":          draft(accounts[0].ID, blairCasey, "", `"dana@example.com"`, "Lunch", "Hi Blair"),
		"recipients reordered": draft(accounts[0].ID, `"casey@example.com","blair@example.com"`, "", "", "Lunch", "Hi Blair"),
		"another account":      draft(accounts[1].ID, blairCasey, "", "", "Lunch", "Hi Blair"),
	}
	refusedStatus := map[string]int{}
	refusedProblem := map[string]string{}
	for name, body := range refused {
		status, raw := postKeyed(t, api, member, sendPath, key, body)
		refusedStatus[name] = status
		refusedProblem[name], _ = problemOf(t, raw)
	}
	theirStatus, their := postKeyed(t, api, admin, sendPath, key, draft(adminAccount, blairCasey, "", "", "Lunch", "Hi Blair"))

	require.Equal(t, http.StatusCreated, bareStatus, string(bare))
	assert.Equal(t, first, outgoingOf(t, bare))
	require.Equal(t, http.StatusCreated, quotedStatus, string(quoted))
	assert.Equal(t, first, outgoingOf(t, quoted))
	for name := range refused {
		assert.Equal(t, http.StatusUnprocessableEntity, refusedStatus[name], name)
		assert.Equal(t, "/api/v0/problems/idempotency-key-reused", refusedProblem[name], name)
	}
	require.Equal(t, http.StatusCreated, theirStatus, string(their))
	assert.NotEqual(t, first.ID, outgoingOf(t, their).ID)
	messages, attempts := savedSends(t, deployment)
	assert.Equal(t, int64(2), messages, "the member's and the administrator's")
	assert.Equal(t, int64(2), attempts)
}

// insertAttempts counts n send attempts of the member with email at at,
// as if they had sent n messages then.
func insertAttempts(t *testing.T, deployment *servertest.Deployment, email string, n int, at time.Time) {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(),
		"INSERT INTO send_attempts (user_id, created_at) SELECT id, $2 FROM users, generate_series(1, $3) WHERE email = $1", email, at, n)
	require.NoError(t, err)
}

// At the send limit a send answers 429 send-throttled with how long to
// wait in Retry-After, while a repeat of a saved request is still answered
// and another member still sends; once the clock passes that wait, the
// member sends again.
func TestOutgoingMessageSendThrottled(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member, admin := deployment.Member(t), deployment.Admin(t)
	account := connectGmail(t, deployment, api, member)
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connectedAccountsPath+"/google", "blair@example.com"))
	adminAccount := listAccounts(t, api, admin)[0].ID
	key := uuid.New().String()
	status, raw := postKeyed(t, api, member, sendPath, key, draftBody(account, "First"))
	require.Equal(t, http.StatusCreated, status, string(raw))
	first := outgoingOf(t, raw)
	// With the first, as many as the short window takes, all now.
	insertAttempts(t, deployment, servertest.MemberEmail, 29, deployment.Clock.Now())

	refusal := jsonRequest(t, http.MethodPost, api.URL.JoinPath(sendPath).String(), draftBody(account, "Second"))
	refusal.Header.Set("Idempotency-Key", uuid.New().String())
	resp, err := member.Do(refusal)
	require.NoError(t, err)
	refused := readAnswer(t, resp)
	repeatStatus, repeat := postKeyed(t, api, member, sendPath, key, draftBody(account, "First"))
	theirStatus, their := postKeyed(t, api, admin, sendPath, uuid.New().String(), draftBody(adminAccount, "Theirs"))
	deployment.Clock.Advance(15 * time.Minute)
	laterStatus, later := postKeyed(t, api, member, sendPath, uuid.New().String(), draftBody(account, "Later"))

	require.Equal(t, http.StatusTooManyRequests, refused.StatusCode)
	assert.Equal(t, "900", refused.Header.Get("Retry-After"), "until the window's earliest attempt leaves it")
	require.Equal(t, http.StatusCreated, repeatStatus, string(repeat))
	assert.Equal(t, first.ID, outgoingOf(t, repeat).ID)
	assert.Equal(t, http.StatusCreated, theirStatus, string(their))
	assert.Equal(t, http.StatusCreated, laterStatus, string(later))
}

// A send from an account Google refused, or whose saved token no key
// opens, answers 409 sending-account-needs-reconnect before the send limit,
// saving and counting nothing, while a repeat of a request saved before is
// still answered.
func TestOutgoingMessageSendUnusable(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	key := uuid.New().String()
	status, raw := postKeyed(t, api, member, sendPath, key, draftBody(account, "Before"))
	require.Equal(t, http.StatusCreated, status, string(raw))
	before := outgoingOf(t, raw)
	// At the limit, which the refusal comes before.
	insertAttempts(t, deployment, servertest.MemberEmail, 29, deployment.Clock.Now())
	var keyID string
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT refresh_token_key_id FROM connected_accounts WHERE id = $1", account).Scan(&keyID))
	cases := []struct{ name, set, unset string }{
		{"Google refused its token", "needs_reconnect_since = now()", "needs_reconnect_since = NULL"},
		{"no key opens its token", "refresh_token_key_id = 'lost'", "refresh_token_key_id = '" + keyID + "'"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := deployment.DB.Exec(t.Context(), "UPDATE connected_accounts SET "+c.set+" WHERE id = $1", account)
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := deployment.DB.Exec(context.Background(), "UPDATE connected_accounts SET "+c.unset+" WHERE id = $1", account)
				assert.NoError(t, err)
			})

			refusedStatus, refused := postKeyed(t, api, member, sendPath, uuid.New().String(), draftBody(account, "After"))
			repeatStatus, repeat := postKeyed(t, api, member, sendPath, key, draftBody(account, "Before"))

			require.Equal(t, http.StatusConflict, refusedStatus, string(refused))
			problem, _ := problemOf(t, refused)
			assert.Equal(t, "/api/v0/problems/sending-account-needs-reconnect", problem)
			require.Equal(t, http.StatusCreated, repeatStatus, string(repeat))
			assert.Equal(t, before.ID, outgoingOf(t, repeat).ID)
			messages, attempts := savedSends(t, deployment)
			assert.Equal(t, int64(1), messages)
			assert.Equal(t, int64(30), attempts)
		})
	}
}

// A member deactivated while their send waits for their row answers 401,
// as every signed-in operation does once no session is left, and saves
// nothing.
func TestOutgoingMessageSendDeactivated(t *testing.T) {
	t.Parallel()

	// Given a deactivation of the member that has not committed.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deactivation := takeLocks(t, deployment, "UPDATE users SET deactivated_at = now() WHERE email = $1", servertest.MemberEmail)

	// When the member sends meanwhile, and the deactivation commits once
	// the send waits for it.
	request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(sendPath).String(), draftBody(account, "Late"))
	request.Header.Set("Idempotency-Key", uuid.New().String())
	answered := sendAway(member, request)
	postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the send waits for the deactivation")
	require.NoError(t, deactivation.Commit(t.Context()))
	got := postgrestest.Receive(t, answered, "the send's answer")

	// Then it is refused as the end of the member's session.
	require.NoError(t, got.err)
	assert.Equal(t, http.StatusUnauthorized, got.status, string(got.body))
	messages, attempts := savedSends(t, deployment)
	assert.Zero(t, messages)
	assert.Zero(t, attempts)
}

// sendingDeployment is a deployment with Gmail and one copy in the role
// all, whose member connected Alex's Gmail and synced it.
func sendingDeployment(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client, int64) {
	t.Helper()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	return deployment, api, member, account
}

// sendPostPath is the path of Gmail's messages.send.
const sendPostPath = "/gmail/v1/users/me/messages/send"

// A message Gmail refuses ends failed and refused, and can be sent again
// or dismissed.
func TestOutgoingMessageSendRefused(t *testing.T) {
	t.Parallel()
	deployment, api, member, account := sendingDeployment(t)
	held := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)

	id := sendMessage(t, api, member, account, "Refused")
	held.Answer(t, http.StatusBadRequest)
	deployment.WaitForJobs(t)

	refused := readOutgoing(t, api, member, id)
	assert.Equal(t, "failed", refused.Status)
	require.NotNil(t, refused.Failure)
	assert.Equal(t, "refused", *refused.Failure)
	assert.True(t, refused.Outstanding)
	assert.Equal(t, []string{"send-again", "dismiss"}, refused.AllowedActions)
}

// A send whose answer never comes stays sending until the check: one Gmail
// has in Sent ends sent, at Gmail's own time for it; one the check cannot
// find ends unknown.
func TestOutgoingMessageSendUnanswered(t *testing.T) {
	t.Parallel()
	deployment, api, member, account := sendingDeployment(t)

	dropped := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)
	found := sendMessage(t, api, member, account, "Dropped")
	dropped.Drop(t)
	deployment.WaitForJobs(t)
	again := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)
	history := deployment.Gmail.Hold(t, http.MethodGet, "/gmail/v1/users/me/history")
	lost := sendMessage(t, api, member, account, "Lost")
	again.Drop(t)
	history.Answer(t, http.StatusNotFound)
	deployment.WaitForJobs(t)

	sent := readOutgoing(t, api, member, found)
	unknown := readOutgoing(t, api, member, lost)
	mailbox := gmailAs(t, deployment, "alex@example.com")
	var gmailTime time.Time
	for _, message := range sentAt(t, mailbox) {
		if message.Header.Get("Subject") != "Dropped" {
			continue
		}
		read, err := mailbox.Users.Messages.Get("me", message.ID).Format("minimal").Do()
		require.NoError(t, err)
		gmailTime = time.UnixMilli(read.InternalDate).UTC()
	}
	assert.Equal(t, "sent", sent.Status)
	require.NotNil(t, sent.SentAt)
	require.False(t, gmailTime.IsZero(), "Gmail's Sent holds the dropped message")
	assert.Equal(t, gmailTime, sent.SentAt.UTC(), "Gmail's time, not the clock's")
	assert.Equal(t, "unknown", unknown.Status)
	assert.Nil(t, unknown.Failure)
	assert.Equal(t, []string{"send-again", "dismiss"}, unknown.AllowedActions)
}

// A message saved from an address Gmail no longer names the account by
// ends failed and sender-changed without being sent, and the account then
// shows Gmail's address. Sent again, its copy goes from that address.
func TestOutgoingMessageSenderChanged(t *testing.T) {
	t.Parallel()
	deployment, api, member, account := sendingDeployment(t)
	_, err := deployment.DB.Exec(t.Context(), "UPDATE connected_accounts SET email = 'alex.old@example.com' WHERE id = $1", account)
	require.NoError(t, err)

	id := sendMessage(t, api, member, account, "Renamed")
	deployment.WaitForJobs(t)
	changed := readOutgoing(t, api, member, id)
	unsent := deployment.Gmail.Requests(http.MethodPost, sendPostPath)
	status, raw := sendJSON(t, member, http.MethodPost, api.URL.JoinPath(sendAgainPath(id)).String(), "")
	require.Equal(t, http.StatusCreated, status, string(raw))
	copied := outgoingOf(t, raw)
	deployment.WaitForJobs(t)

	assert.Equal(t, "alex.old@example.com", changed.From)
	assert.Equal(t, "failed", changed.Status)
	require.NotNil(t, changed.Failure)
	assert.Equal(t, "sender-changed", *changed.Failure)
	assert.Zero(t, unsent)
	assert.Equal(t, "alex@example.com", listAccounts(t, api, member)[0].Email)
	assert.Equal(t, "alex@example.com", copied.From)
	assert.Equal(t, "sent", readOutgoing(t, api, member, copied.ID).Status)
	sent := sentWith(t, deployment, "Renamed")
	require.Len(t, sent, 1)
	assert.Equal(t, []string{"alex@example.com"}, headerAddresses(t, sent[0].Header, "From"))
}

// savedStatus returns the status and failure saved for message id, the
// failure empty for none, read from the database, as a deactivated member
// can no longer read it.
func savedStatus(t *testing.T, deployment *servertest.Deployment, id uuid.UUID) (string, string) {
	t.Helper()
	var status, failure string
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT status, coalesce(failure, '') FROM outgoing_messages WHERE id = $1", id).Scan(&status, &failure))
	return status, failure
}

// A waiting message whose account stopped before a worker sends it ends
// failed with the reason, sending nothing: Google refused the account's
// token, no key opens it, or its member was deactivated. One whose account
// was disconnected is gone, and its send ends without an error.
func TestOutgoingMessageAccountStopped(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	account := connectGmail(t, deployment, api, member)
	worker := deployment.StartCopy(t, workerOptions)
	deployment.WaitForJobs(t)
	worker.Stop(t)
	var keyID string
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT refresh_token_key_id FROM connected_accounts WHERE id = $1", account).Scan(&keyID))
	accountRow := "UPDATE connected_accounts SET %s WHERE id = $1"
	memberRow := "UPDATE users SET %s WHERE id = (SELECT user_id FROM connected_accounts WHERE id = $1)"
	cases := []struct {
		name, row, set, unset, failure string
	}{
		{"Google refused its token", accountRow, "needs_reconnect_since = now()", "needs_reconnect_since = NULL", "needs-reconnect"},
		{"no key opens its token", accountRow, "refresh_token_key_id = 'lost'", "refresh_token_key_id = '" + keyID + "'", "token-unreadable"},
		{"its member was deactivated", memberRow, "deactivated_at = now()", "deactivated_at = NULL", "deactivated"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			id := sendMessage(t, api, member, account, "Stopped")
			_, err := deployment.DB.Exec(t.Context(), fmt.Sprintf(c.row, c.set), account)
			require.NoError(t, err)
			t.Cleanup(func() {
				_, err := deployment.DB.Exec(context.Background(), fmt.Sprintf(c.row, c.unset), account)
				assert.NoError(t, err)
			})

			stepWorker := deployment.StartCopy(t, workerOptions)
			deployment.WaitForJobs(t)
			stepWorker.Stop(t)

			status, failure := savedStatus(t, deployment, id)
			assert.Equal(t, "failed", status)
			assert.Equal(t, c.failure, failure)
		})
	}
	t.Run("disconnected", func(t *testing.T) {
		id := sendMessage(t, api, member, account, "Gone")
		request, err := http.NewRequest(http.MethodDelete, api.URL.JoinPath(connectedAccountsPath, strconv.FormatInt(account, 10)).String(), nil)
		require.NoError(t, err)
		resp, err := member.Do(request)
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, readAnswer(t, resp).StatusCode)

		gone := deployment.StartCopy(t, workerOptions)
		deployment.WaitForJobs(t)

		assert.Contains(t, gone.Logs(), `level=INFO msg="outgoing message" message_id=`+id.String())
		var left int64
		require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM outgoing_messages WHERE id = $1", id).Scan(&left))
		assert.Zero(t, left)
		assert.Equal(t, dbos.WorkflowStatusSuccess, runOf(t, deployment, outgoingMessageRun(id)).Status)
	})
	assert.Zero(t, deployment.Gmail.Requests(http.MethodPost, sendPostPath))
}

// outgoingMessageRun returns the ID of the send job of message id.
func outgoingMessageRun(id uuid.UUID) string {
	return "amplop.outgoing-message/" + id.String()
}

// runOf returns the job run id.
func runOf(t *testing.T, deployment *servertest.Deployment, id string) dbos.WorkflowStatus {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterWorkflowIDs(id))
	require.NoError(t, err)
	require.Len(t, runs, 1)
	return runs[0]
}

// A worker that stops while Gmail works on a send lets the send save
// Gmail's answer: the message reads sent, and Gmail holds it once.
func TestOutgoingMessageSendDuringStop(t *testing.T) {
	t.Parallel()

	// Given a send that reached Gmail, its reply held.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	member := deployment.Member(t)
	workerOptions := servertest.CopyOptions{Role: servertest.Worker}
	worker := deployment.StartCopy(t, workerOptions)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	held := deployment.Gmail.Hold(t, http.MethodPost, sendPostPath)
	id := sendMessage(t, api, member, account, "Stopping")
	held.Accepted(t)

	// When the worker stops, and Gmail's reply arrives meanwhile.
	stopped := make(chan *failureRecorder, 1)
	go func() { stopped <- record(t, func(t testing.TB) { worker.Stop(t) }) }()
	require.Eventually(t, func() bool { return strings.Contains(worker.Logs(), `msg="shutting down HTTP server"`) }, shutdownWait, shutdownPoll)
	held.Release(t)
	stop := postgrestest.Receive(t, stopped, "the worker's stop")
	statusAfterStop := messageStatus(t, api, member, id)
	deployment.StartCopy(t, workerOptions)
	deployment.WaitForJobs(t)

	// Then the stop let the send save its answer.
	require.False(t, stop.Failed(), stop.Messages())
	assert.Equal(t, "sent", statusAfterStop)
	assert.Len(t, sentAt(t, gmailAs(t, deployment, "alex@example.com")), 1)
}

// A reply from the account that holds the answered message takes its
// subject with "Re: ", carries In-Reply-To and References naming it, and
// asks Gmail for its thread. The emulator also threads a message by those
// headers, which Gmail alone does not, so a reply to a message whose
// Message-ID amplop does not write again, and which carries neither, shows
// the thread it was sent into.
func TestOutgoingMessageReply(t *testing.T) {
	t.Parallel()
	deployment, api, member, account := sendingDeployment(t)
	reply := func(providerID string) outgoingMessage {
		t.Helper()
		answered := syncedMessageID(t, deployment, account, providerID)
		status, raw := postKeyed(t, api, member, repliesPath(answered), uuid.New().String(), replyBody(account))
		require.Equal(t, http.StatusCreated, status, string(raw))
		return outgoingOf(t, raw)
	}

	threaded := reply("m1")
	unthreaded := reply("m3")
	deployment.WaitForJobs(t)

	assert.Equal(t, "Re: Hello", threaded.Subject)
	assert.True(t, threaded.Reply)
	assert.Equal(t, "Re: Quoted", unthreaded.Subject)
	assert.False(t, unthreaded.Reply, "no Message-ID to answer")
	mailbox := gmailAs(t, deployment, "alex@example.com")
	sent := map[string]sentMail{}
	for _, message := range sentAt(t, mailbox) {
		sent[message.Header.Get("Subject")] = message
	}
	require.Len(t, sent, 2)
	assert.Equal(t, "t-hello", sent["Re: Hello"].ThreadID)
	assert.Equal(t, "<hello@example.net>", sent["Re: Hello"].Header.Get("In-Reply-To"))
	assert.Equal(t, "<hello@example.net>", sent["Re: Hello"].Header.Get("References"))
	assert.Equal(t, "t-quoted", sent["Re: Quoted"].ThreadID, "the answered message's thread, asked for by its ID")
	assert.Empty(t, sent["Re: Quoted"].Header.Get("In-Reply-To"))
	assert.Equal(t, "sent", readOutgoing(t, api, member, threaded.ID).Status)
}

// A reply takes no subject, needs a key as a send does, refuses what a
// send refuses, and answers 404 message-not-found for a message the member
// does not have, another member's included, saving and counting nothing.
func TestOutgoingMessageReplyInvalid(t *testing.T) {
	t.Parallel()
	deployment, api, member, account := sendingDeployment(t)
	admin := deployment.Admin(t)
	require.Equal(t, "connected", connectAs(t, deployment, api, admin, connectedAccountsPath+"/google", "blair@example.com"))
	deployment.WaitForJobs(t)
	answered := syncedMessageID(t, deployment, account, "m1")
	theirs := syncedMessageID(t, deployment, listAccounts(t, api, admin)[0].ID, "m2")
	from := `"connectedAccountId":` + strconv.FormatInt(account, 10)
	cases := []struct {
		name, key string
		answered  uuid.UUID
		body      string
		status    int
		problem   string
		location  string
	}{
		{"a subject", "", answered, `{` + from + `,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Hi","body":"Yes"}`, http.StatusUnprocessableEntity, "/api/v0/problems/validation-error", "body.subject"},
		{"no key", "-", answered, replyBody(account), http.StatusUnprocessableEntity, "/api/v0/problems/validation-error", "header.Idempotency-Key"},
		{"no recipients", "", answered, `{` + from + `,"to":[],"cc":[],"bcc":[],"body":"Yes"}`, http.StatusUnprocessableEntity, "/api/v0/problems/validation-error", "body.to"},
		{"another member's message", "", theirs, replyBody(account), http.StatusNotFound, "/api/v0/problems/message-not-found", ""},
		{"no such message", "", uuid.New(), replyBody(account), http.StatusNotFound, "/api/v0/problems/message-not-found", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key := c.key
			switch key {
			case "":
				key = uuid.New().String()
			case "-":
				key = ""
			}

			status, raw := postKeyed(t, api, member, repliesPath(c.answered), key, c.body)

			require.Equal(t, c.status, status, string(raw))
			problem, location := problemOf(t, raw)
			assert.Equal(t, c.problem, problem)
			assert.Equal(t, c.location, location)
			messages, attempts := savedSends(t, deployment)
			assert.Zero(t, messages)
			assert.Zero(t, attempts)
		})
	}
}

// A repeated reply returns the first, even once a sync deleted the
// answered message; its key with another answered message, or with a new
// message of the same content, answers 422 idempotency-key-reused.
func TestOutgoingMessageReplyRepeated(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &outgoingSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	answered := syncedMessageID(t, deployment, account, "m1")
	key := uuid.New().String()
	status, raw := postKeyed(t, api, member, repliesPath(answered), key, replyBody(account))
	require.Equal(t, http.StatusCreated, status, string(raw))
	first := outgoingOf(t, raw)
	_, err := deployment.DB.Exec(t.Context(), "DELETE FROM messages WHERE id = $1", answered)
	require.NoError(t, err)

	repeatStatus, repeat := postKeyed(t, api, member, repliesPath(answered), key, replyBody(account))
	otherStatus, other := postKeyed(t, api, member, repliesPath(uuid.New()), key, replyBody(account))
	// The reply's own recipients, subject and body, so only the answered
	// message differs.
	newStatus, newMessage := postKeyed(t, api, member, sendPath, key,
		`{"connectedAccountId":`+strconv.FormatInt(account, 10)+`,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"Re: Hello","body":"Yes, see you then."}`)

	require.Equal(t, http.StatusCreated, repeatStatus, string(repeat))
	assert.Equal(t, first.ID, outgoingOf(t, repeat).ID)
	for name, refused := range map[string][]byte{"another answered message": other, "a new message": newMessage} {
		problem, _ := problemOf(t, refused)
		assert.Equal(t, "/api/v0/problems/idempotency-key-reused", problem, name)
	}
	assert.Equal(t, http.StatusUnprocessableEntity, otherStatus)
	assert.Equal(t, http.StatusUnprocessableEntity, newStatus)
	messages, attempts := savedSends(t, deployment)
	assert.Equal(t, int64(1), messages)
	assert.Equal(t, int64(1), attempts)
}
