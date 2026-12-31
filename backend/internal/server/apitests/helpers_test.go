package apitests

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"io"
	"mime/quotedprintable"
	"net/http"
	netmail "net/mail"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/oauth2"
	"google.golang.org/api/gmail/v1"
	"google.golang.org/api/option"

	"amplop/internal/identity/systememail"
	"amplop/internal/identity/systememail/smtp/smtptest"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
)

// resetLinkWorkflow names the job a password reset request saves.
const resetLinkWorkflow = "amplop.password-reset-link"

// changedNoticeWorkflow names the job a completed password reset saves.
const changedNoticeWorkflow = "amplop.password-changed-notice"

// Schedules a test fires or leaves out, by the names an operator sees,
// which stay once released.
const (
	syncSchedule          = "amplop.sync.minutely"
	messageBodiesSchedule = "amplop.message-bodies.minutely"
	sessionCleanup        = "amplop.cleanup.sessions"
	challengeCleanup      = "amplop.cleanup.sign-in-challenges"
	waitingCodesCleanup   = "amplop.cleanup.waiting-backup-codes"
)

// workerSchedules are the crons of every schedule a worker with Gmail
// saves, by name: four cleanups hourly, the other seven daily at 02:00.
var workerSchedules = map[string]string{
	attemptCleanup:                            "0 0 * * * *",
	"amplop.cleanup.registration-links":       "0 0 * * * *",
	"amplop.cleanup.succeeded-workflow-runs":  "0 0 * * * *",
	"amplop.cleanup.failed-workflow-runs":     "0 0 * * * *",
	"amplop.cleanup.email-verification-links": "0 0 2 * * *",
	"amplop.cleanup.password-reset-links":     "0 0 2 * * *",
	sessionCleanup:                            "0 0 2 * * *",
	challengeCleanup:                          "0 0 2 * * *",
	waitingCodesCleanup:                       "0 0 2 * * *",
	"amplop.cleanup.connect-states":           "0 0 2 * * *",
	"amplop.cleanup.unused-message-content":   "0 0 2 * * *",
	syncSchedule:                              "0 * * * * *",
	messageBodiesSchedule:                     "0 * * * * *",
	"amplop.search-rebuild.nightly":           "0 0 3 * * *",
}

// answer is what a test reads of a server's answer once its body is read
// and closed.
type answer struct {
	StatusCode int
	Header     http.Header
}

// Cookies returns the cookies the answer sets.
func (a answer) Cookies() []*http.Cookie {
	return (&http.Response{Header: a.Header}).Cookies()
}

// post sends body as JSON to target with client, and returns the answer.
func post(t testing.TB, client *http.Client, target, body string) answer {
	t.Helper()
	resp, err := client.Post(target, "application/json", strings.NewReader(body))
	require.NoError(t, err)
	return readAnswer(t, resp)
}

// put sends body as JSON to target with client's PUT, and returns the
// answer.
func put(t testing.TB, client *http.Client, target, body string) answer {
	t.Helper()
	request, err := http.NewRequest(http.MethodPut, target, strings.NewReader(body))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(request)
	require.NoError(t, err)
	return readAnswer(t, resp)
}

// readAnswer reads and closes resp's body, so its connection is reused,
// and returns the answer.
func readAnswer(t testing.TB, resp *http.Response) answer {
	t.Helper()
	_, err := io.Copy(io.Discard, resp.Body)
	require.NoError(t, err)
	require.NoError(t, resp.Body.Close())
	return answer{StatusCode: resp.StatusCode, Header: resp.Header}
}

// sendRequest sends request with client and returns the answer's status
// and body.
func sendRequest(t testing.TB, client *http.Client, request *http.Request) (int, []byte) {
	t.Helper()
	resp, err := client.Do(request)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, body
}

// getJSON gets target with client, requires status want, and decodes the
// answer into out.
func getJSON(t testing.TB, client *http.Client, target string, want int, out any) {
	t.Helper()
	resp, err := client.Get(target)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, want, resp.StatusCode)
	require.NoError(t, json.NewDecoder(resp.Body).Decode(out))
}

// useMailServer starts a mail server of the test's own and saves it as the
// system email settings through api, as the administrator admin, and
// returns it.
func useMailServer(t *testing.T, api *servertest.Copy, admin *http.Client) *smtptest.Server {
	t.Helper()
	mail := &smtptest.Server{Security: systememail.SecurityNone}
	settings := mail.Start(t)
	body := `{"host":"127.0.0.1","port":` + strconv.Itoa(settings.Port) + `,"security":"none","fromAddress":"amplop@example.com","fromName":"amplop","currentPassword":"` + servertest.AdminPassword + `"}`
	resp := put(t, admin, api.URL.JoinPath("/api/v0/system-email").String(), body)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return mail
}

// linkSecret returns the secret of the link to the web app's path, e.g.
// "/verify-email", that message carries.
func linkSecret(t *testing.T, message smtptest.Message, path string) string {
	t.Helper()
	_, after, found := strings.Cut(messageText(t, message), path+"#secret=")
	require.True(t, found, "the message has no link to %s", path)
	secret, _, _ := strings.Cut(after, "\n")
	return strings.TrimSpace(secret)
}

// askResetLink asks api for a password reset link for email, as the web
// app does, which saves a job for a worker.
func askResetLink(t testing.TB, deployment *servertest.Deployment, api *servertest.Copy, email string) {
	t.Helper()
	resp := post(t, deployment.Client, api.URL.JoinPath(passwordResetLinksPath).String(), `{"email":"`+email+`"}`)
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
}

// runStatus returns the status of the only run of workflow.
func runStatus(t *testing.T, deployment *servertest.Deployment, workflow string) dbos.WorkflowStatus {
	t.Helper()
	runs, err := dbos.ListWorkflows(deployment.Jobs(t), dbos.WithFilterName(workflow))
	require.NoError(t, err)
	require.Len(t, runs, 1)
	return runs[0]
}

// syncNow fires the sync schedule, which syncs every account due, and
// waits for the syncs to end.
func syncNow(t testing.TB, deployment *servertest.Deployment) {
	t.Helper()
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), syncSchedule)
	require.NoError(t, err)
	deployment.WaitForJobs(t)
}

// connectGmail connects the seed's account for member through api, as a
// browser does through Google's consent page, and returns the account's ID.
func connectGmail(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, member *http.Client) int64 {
	t.Helper()

	// Ask amplop for Google's consent page, and agree there.
	resp, err := member.Post(api.URL.JoinPath("/api/v0/connected-accounts/google").String(), "application/json", nil)
	require.NoError(t, err)
	var started struct{ Data struct{ URL string } }
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&started))
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	back := deployment.Gmail.Consent(t, started.Data.URL, "alex@example.com")

	// Follow Google's redirect back to amplop, as a page load.
	callback := api.URL.JoinPath(back.Path)
	callback.RawQuery = back.RawQuery
	request, err := http.NewRequest(http.MethodGet, callback.String(), nil)
	require.NoError(t, err)
	request.Header.Set("Sec-Fetch-Site", "cross-site")
	request.Header.Set("Sec-Fetch-Mode", "navigate")
	request.Header.Set("Sec-Fetch-Dest", "document")
	resp, err = member.Do(request)
	require.NoError(t, err)
	resp.Body.Close()
	require.Equal(t, http.StatusSeeOther, resp.StatusCode)
	require.Equal(t, "/connected-accounts?outcome=connected", resp.Header.Get("Location"))

	var accounts struct {
		Data struct{ Accounts []struct{ ID int64 } }
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	require.Len(t, accounts.Data.Accounts, 1)
	return accounts.Data.Accounts[0].ID
}

// sendMessage sends a message with subject from member's Gmail account
// through api, as the web app does, and returns the message's ID.
func sendMessage(t *testing.T, api *servertest.Copy, member *http.Client, account int64, subject string) uuid.UUID {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, api.URL.JoinPath("/api/v0/outgoing-messages").String(), strings.NewReader(
		`{"connectedAccountId":`+strconv.FormatInt(account, 10)+`,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"`+subject+`","body":"Hi Blair"}`))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", uuid.New().String())
	resp, err := member.Do(request)
	require.NoError(t, err)
	defer resp.Body.Close()
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	var message struct{ Data struct{ ID uuid.UUID } }
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&message))
	return message.Data.ID
}

// conversationSubjects returns the subject of each of member's
// conversations in place, one per message, e.g. place inbox, as api lists
// them.
func conversationSubjects(t *testing.T, api *servertest.Copy, member *http.Client, place string) []string {
	t.Helper()
	var list struct {
		Data struct {
			Conversations []struct {
				Subject      string
				MessageCount int `json:"messageCount"`
			}
		}
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/conversations").String()+"?place="+place, http.StatusOK, &list)
	subjects := []string{}
	for _, c := range list.Data.Conversations {
		for range c.MessageCount {
			subjects = append(subjects, c.Subject)
		}
	}
	return subjects
}

// listedConversation is what a test reads of one conversation in a list,
// or in an action's or a change's answer.
type listedConversation struct {
	ID           uuid.UUID
	Date         time.Time
	Subject      string
	MessageCount int `json:"messageCount"`
	Participants []struct{ Name, Address string }
	Unread       bool
	Starred      bool
	Inbox        bool
	Sent         bool
	AllMail      bool        `json:"allMail"`
	LabelIDs     []uuid.UUID `json:"labelIds"`
}

// listConversations returns member's conversations as api lists them for
// query, e.g. "place=inbox", in their order.
func listConversations(t testing.TB, api *servertest.Copy, member *http.Client, query string) []listedConversation {
	t.Helper()
	var list struct {
		Data struct{ Conversations []listedConversation }
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/conversations").String()+"?"+query, http.StatusOK, &list)
	return list.Data.Conversations
}

// conversationsIn returns member's conversations in place, e.g. inbox, as
// api lists them, by subject.
func conversationsIn(t testing.TB, api *servertest.Copy, member *http.Client, place string) map[string]listedConversation {
	t.Helper()
	bySubject := map[string]listedConversation{}
	for _, c := range listConversations(t, api, member, "place="+place) {
		bySubject[c.Subject] = c
	}
	return bySubject
}

// sendJSON sends body as JSON to target with method and client, and returns
// the answer's status and body.
func sendJSON(t testing.TB, client *http.Client, method, target, body string) (int, []byte) {
	t.Helper()
	return sendRequest(t, client, jsonRequest(t, method, target, body))
}

// jsonRequest returns a request of method to target with body, sent as
// JSON unless empty.
func jsonRequest(t testing.TB, method, target, body string) *http.Request {
	t.Helper()
	request, err := http.NewRequest(method, target, strings.NewReader(body))
	require.NoError(t, err)
	if body != "" {
		request.Header.Set("Content-Type", "application/json")
	}
	return request
}

// awayAnswer is what a request sent on a goroutine of its own got back.
type awayAnswer struct {
	status int
	header http.Header
	body   []byte
	err    error
}

// sendAway sends request with client on a goroutine of its own, e.g. one
// that waits for a held Gmail reply, and returns where its answer
// arrives. The goroutine may not fail the test, so an error arrives in
// the answer for the test to check.
func sendAway(client *http.Client, request *http.Request) <-chan awayAnswer {
	answered := make(chan awayAnswer, 1)
	go func() {
		resp, err := client.Do(request)
		if err != nil {
			answered <- awayAnswer{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		answered <- awayAnswer{status: resp.StatusCode, header: resp.Header, body: body, err: err}
	}()
	return answered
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

// problemOf returns the type of the problem raw holds, and the location of
// its first input error, empty for none.
func problemOf(t testing.TB, raw []byte) (string, string) {
	t.Helper()
	var problem struct {
		Type   string
		Errors []struct{ Location string }
	}
	require.NoError(t, json.Unmarshal(raw, &problem), string(raw))
	if len(problem.Errors) == 0 {
		return problem.Type, ""
	}
	return problem.Type, problem.Errors[0].Location
}

// inputMessageOf returns the message of the first input error of the
// problem raw holds, empty for none.
func inputMessageOf(t testing.TB, raw []byte) string {
	t.Helper()
	var problem struct {
		Errors []struct{ Message string }
	}
	require.NoError(t, json.Unmarshal(raw, &problem), string(raw))
	if len(problem.Errors) == 0 {
		return ""
	}
	return problem.Errors[0].Message
}

// gmailLabels returns the labels of the message id at Gmail, read with
// mail.
func gmailLabels(t testing.TB, mail *gmail.Service, id string) []string {
	t.Helper()
	message, err := mail.Users.Messages.Get("me", id).Format("minimal").Do()
	require.NoError(t, err)
	return message.LabelIds
}

// messageStatus returns the status of member's outgoing message id, as api
// gives it.
func messageStatus(t *testing.T, api *servertest.Copy, member *http.Client, id uuid.UUID) string {
	t.Helper()
	var message struct{ Data struct{ Status string } }
	getJSON(t, member, api.URL.JoinPath("/api/v0/outgoing-messages", id.String()).String(), http.StatusOK, &message)
	return message.Data.Status
}

// takeLocks runs statement with args, e.g. one that locks a row, in a
// transaction of the test's own on the deployment's database, and returns
// the transaction, whose locks hold until the test rolls it back. It is
// rolled back when the test ends, if the test stops before.
func takeLocks(t *testing.T, deployment *servertest.Deployment, statement string, args ...any) pgx.Tx {
	t.Helper()
	holder, err := deployment.DB.Begin(t.Context())
	require.NoError(t, err)
	// After the test's own rollback, this one only reports a closed
	// transaction.
	t.Cleanup(func() { holder.Rollback(context.Background()) }) //nolint:errcheck // Its error only says the transaction already ended.
	_, err = holder.Exec(t.Context(), statement, args...)
	require.NoError(t, err)
	return holder
}

// noteWriters makes the deployment's database note each session that adds a row
// to table, and returns the function that reads their application_name.
func noteWriters(t *testing.T, deployment *servertest.Deployment, table string) func() []string {
	t.Helper()
	_, err := deployment.DB.Exec(t.Context(), `CREATE SCHEMA noted; CREATE TABLE noted.writers (name text);
		CREATE FUNCTION noted.write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN
			INSERT INTO noted.writers VALUES (current_setting('application_name')); RETURN NEW;
		END $$;
		CREATE TRIGGER note BEFORE INSERT ON `+table+` FOR EACH ROW EXECUTE FUNCTION noted.write()`)
	require.NoError(t, err)
	return func() []string {
		t.Helper()
		rows, err := deployment.DB.Query(t.Context(), "SELECT name FROM noted.writers")
		require.NoError(t, err)
		names, err := pgx.CollectRows(rows, pgx.RowTo[string])
		require.NoError(t, err)
		return names
	}
}

// releaseGivenUp rolls holder back once no client session on the
// deployment's database waits for a lock; waitingSessions in postgrestest
// says why only clients count. A request answered because its time for a
// write ran out has only asked PostgreSQL to cancel the write: releasing
// the lock before the cancel arrives lets the write happen after all.
func releaseGivenUp(t *testing.T, deployment *servertest.Deployment, holder pgx.Tx) {
	t.Helper()
	require.Eventually(t, func() bool {
		var none bool
		err := deployment.DB.QueryRow(t.Context(),
			"SELECT count(*) = 0 FROM pg_stat_activity WHERE datname = current_database() AND wait_event_type = 'Lock' AND backend_type = 'client backend'").Scan(&none)
		return err == nil && none
	}, 10*time.Second, 10*time.Millisecond, "the write still waits for the lock")
	require.NoError(t, holder.Rollback(t.Context()))
}

// Waits of [crashWhileHeld]: a copy logs its shutdown in milliseconds;
// the bound only decides how long a failing test takes to say so.
const (
	shutdownWait = 10 * time.Second
	shutdownPoll = 5 * time.Millisecond
)

// crashWhileHeld crashes worker, releases held once the copy is shutting
// down, so Gmail's reply arrives during the crash, and waits for the crash
// to end. It fails the test if the crash does.
func crashWhileHeld(t *testing.T, worker *servertest.Copy, held *googleemulator.HeldReply) {
	t.Helper()
	crashed := make(chan *failureRecorder, 1)
	go func() { crashed <- record(t, func(t testing.TB) { worker.Crash(t) }) }()
	require.Eventually(t, func() bool { return strings.Contains(worker.Logs(), `msg="shutting down HTTP server"`) }, shutdownWait, shutdownPoll)
	held.Release(t)
	crash := <-crashed
	require.False(t, crash.Failed(), crash.Messages())
}

// mailApp is a second OAuth client at the emulator: the member's own mail
// app, which changes the mailbox outside amplop, with Gmail's full scope,
// which deleting a message for good needs.
var mailApp = googleemulator.Client{
	ID:           "mail-app.apps.googleusercontent.com",
	Secret:       "mail-app-secret",
	RedirectURIs: []string{"http://127.0.0.1/mail-app"},
}

// gmailAs returns a Gmail client for email at the deployment's emulator,
// signed in through mailApp, as the member's own mail app is.
func gmailAs(t testing.TB, deployment *servertest.Deployment, email string) *gmail.Service {
	t.Helper()
	base := deployment.Gmail.BaseURL.Scheme + "://" + deployment.Gmail.BaseURL.Host
	config := oauth2.Config{
		ClientID:     mailApp.ID,
		ClientSecret: mailApp.Secret,
		RedirectURL:  mailApp.RedirectURIs[0],
		Scopes:       []string{gmail.MailGoogleComScope},
		Endpoint:     oauth2.Endpoint{AuthURL: base + "/o/oauth2/v2/auth", TokenURL: base + "/oauth2/token"},
	}
	back := deployment.Gmail.Consent(t, config.AuthCodeURL("state"), email)
	token, err := config.Exchange(t.Context(), back.Query().Get("code"))
	require.NoError(t, err)
	service, err := gmail.NewService(t.Context(), option.WithHTTPClient(config.Client(t.Context(), token)), option.WithEndpoint(base+"/"))
	require.NoError(t, err)
	return service
}

// googleSeed is a Google account with one message in its inbox.
var googleSeed = googleemulator.Seed{
	Users: []googleemulator.User{{Email: "alex@example.com", Name: "Alex"}},
	Messages: []googleemulator.Message{{
		ID: "m1", Mailbox: "alex@example.com", From: "Blair <blair@example.com>",
		Subject: "Hello", Body: "Hi Alex", HTML: "<p>Hi Alex</p>",
	}},
}

// outgoingMessagesPath is where outgoing messages are sent and read.
const outgoingMessagesPath = "/api/v0/outgoing-messages"

// outgoingMessage is what a test reads of an outgoing message, listed or
// read alone, Body then empty.
type outgoingMessage struct {
	ID                 uuid.UUID
	ConnectedAccountID int64 `json:"connectedAccountId"`
	From               string
	To, Cc, Bcc        []string
	Subject            string
	Body               string
	Status             string
	Failure            *string
	SentAgainAs        *uuid.UUID `json:"sentAgainAs"`
	DismissedAt        *time.Time `json:"dismissedAt"`
	Outstanding        bool
	Reply              bool
	CreatedAt          time.Time  `json:"createdAt"`
	SentAt             *time.Time `json:"sentAt"`
	AllowedActions     []string   `json:"allowedActions"`
}

// outgoingOf returns the message raw, an answer's body, holds.
func outgoingOf(t testing.TB, raw []byte) outgoingMessage {
	t.Helper()
	var answer struct{ Data outgoingMessage }
	require.NoError(t, json.Unmarshal(raw, &answer), string(raw))
	return answer.Data
}

// readOutgoing returns client's outgoing message id as api gives it.
func readOutgoing(t testing.TB, api *servertest.Copy, client *http.Client, id uuid.UUID) outgoingMessage {
	t.Helper()
	var answer struct{ Data outgoingMessage }
	getJSON(t, client, api.URL.JoinPath(outgoingMessagesPath, id.String()).String(), http.StatusOK, &answer)
	return answer.Data
}

// listOutgoing returns client's outgoing messages as api lists them.
func listOutgoing(t testing.TB, api *servertest.Copy, client *http.Client) []outgoingMessage {
	t.Helper()
	var answer struct {
		Data struct{ Messages []outgoingMessage }
	}
	getJSON(t, client, api.URL.JoinPath(outgoingMessagesPath).String(), http.StatusOK, &answer)
	return answer.Data.Messages
}

// postKeyed sends body as JSON to path at api with client, under the
// Idempotency-Key key unless empty, and returns the answer's status and
// body.
func postKeyed(t testing.TB, api *servertest.Copy, client *http.Client, path, key, body string) (int, []byte) {
	t.Helper()
	request := jsonRequest(t, http.MethodPost, api.URL.JoinPath(path).String(), body)
	if key != "" {
		request.Header.Set("Idempotency-Key", key)
	}
	return sendRequest(t, client, request)
}

// draftBody returns a Send Message body from account to blair@example.com
// with subject.
func draftBody(account int64, subject string) string {
	return `{"connectedAccountId":` + strconv.FormatInt(account, 10) + `,"to":["blair@example.com"],"cc":[],"bcc":[],"subject":"` + subject + `","body":"Hi Blair"}`
}

// sentMail is a message in a mailbox's Sent at Gmail, as a mail app reads
// it.
type sentMail struct {
	ID       string
	ThreadID string
	Header   netmail.Header
	Body     string
}

// sentAt returns the messages in Sent of the mailbox a mail app reaches
// with mailbox.
func sentAt(t testing.TB, mailbox *gmail.Service) []sentMail {
	t.Helper()
	list, err := mailbox.Users.Messages.List("me").LabelIds("SENT").Do()
	require.NoError(t, err)
	var sent []sentMail
	for _, listed := range list.Messages {
		message, err := mailbox.Users.Messages.Get("me", listed.Id).Format("raw").Do()
		require.NoError(t, err)
		raw, err := base64.URLEncoding.DecodeString(message.Raw)
		require.NoError(t, err)
		parsed, err := netmail.ReadMessage(bytes.NewReader(raw))
		require.NoError(t, err)
		body, err := io.ReadAll(quotedprintable.NewReader(parsed.Body))
		require.NoError(t, err)
		sent = append(sent, sentMail{ID: message.Id, ThreadID: message.ThreadId, Header: parsed.Header, Body: string(body)})
	}
	return sent
}

// setCookieOf returns the one cookie with name that an answer with header
// sets.
func setCookieOf(t testing.TB, header http.Header, name string) *http.Cookie {
	t.Helper()
	var found []*http.Cookie
	for _, cookie := range (answer{Header: header}).Cookies() {
		if cookie.Name == name {
			found = append(found, cookie)
		}
	}
	require.Len(t, found, 1, "Set-Cookie headers for %s", name)
	return found[0]
}

// assertSetsCookie checks that an answer with header gives the browser the
// cookie with name for lifetime, and returns the cookie's secret.
func assertSetsCookie(t testing.TB, header http.Header, name string, lifetime time.Duration) string {
	t.Helper()
	cookie := setCookieOf(t, header, name)
	assert.NotEmpty(t, cookie.Value)
	assert.Equal(t, int(lifetime/time.Second), cookie.MaxAge, "the cookie lives as long as what it opens")
	assertHostCookie(t, cookie)
	return cookie.Value
}

// assertClearsCookie checks that an answer with header makes the browser
// drop its cookie with name.
func assertClearsCookie(t testing.TB, header http.Header, name string) {
	t.Helper()
	cookie := setCookieOf(t, header, name)
	assert.Empty(t, cookie.Value)
	assert.Negative(t, cookie.MaxAge)
	assertHostCookie(t, cookie)
}

// assertHostCookie checks the attributes a browser asks of a cookie whose
// name starts with __Host-, without which it ignores the cookie, set or
// cleared alike (RFC 6265bis, section 4.1.3.2), and amplop's own two:
// scripts cannot read it, and another site's writes do not carry it.
func assertHostCookie(t testing.TB, cookie *http.Cookie) {
	t.Helper()
	assert.True(t, cookie.Secure)
	assert.Equal(t, "/", cookie.Path)
	assert.Empty(t, cookie.Domain)
	assert.True(t, cookie.HttpOnly)
	assert.Equal(t, http.SameSiteLaxMode, cookie.SameSite)
}

// retryAfter returns the wait an answer with header names.
func retryAfter(t testing.TB, header http.Header) time.Duration {
	t.Helper()
	seconds, err := strconv.Atoi(header.Get("Retry-After"))
	require.NoError(t, err)
	return time.Duration(seconds) * time.Second
}

// savedSession is what a test reads of a row of sessions.
type savedSession struct {
	CreatedAt, LastUsedAt, ExpiresAt time.Time
	UserAgent, SignedInFrom          string
}

// newestSession returns the session user signed in to last, with an empty
// browser or address where none was saved.
func newestSession(t testing.TB, deployment *servertest.Deployment, user int64) savedSession {
	t.Helper()
	rows, err := deployment.DB.Query(t.Context(), `SELECT created_at, last_used_at, expires_at, coalesce(user_agent, ''), coalesce(host(signed_in_from), '')
		FROM transient.sessions WHERE user_id = $1 ORDER BY created_at DESC LIMIT 1`, user)
	require.NoError(t, err)
	saved, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[savedSession])
	require.NoError(t, err)
	saved.CreatedAt, saved.LastUsedAt, saved.ExpiresAt = saved.CreatedAt.UTC(), saved.LastUsedAt.UTC(), saved.ExpiresAt.UTC()
	return saved
}

// rowsOf returns how many rows about user table holds, e.g.
// transient.sessions, expired ones included.
func rowsOf(t testing.TB, deployment *servertest.Deployment, table string, user int64) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT count(*) FROM "+pgx.Identifier(strings.Split(table, ".")).Sanitize()+" WHERE user_id = $1", user).Scan(&count))
	return count
}

// expiredSessions is how many sessions [saveExpiredSessions] saves.
const expiredSessions = 2

// saveExpiredSessions saves two sessions of user that have ended: one that
// reached its own end just now, though used a moment ago, and one with time
// left that nobody has used for exactly 7 days, session's idleTimeout.
func saveExpiredSessions(t testing.TB, deployment *servertest.Deployment, user int64) {
	t.Helper()
	now := deployment.Clock.Now()
	_, err := deployment.DB.Exec(t.Context(), `INSERT INTO transient.sessions (token_hash, user_id, created_at, last_used_at, expires_at) VALUES
		(sha256(('ended' || $1::bigint)::bytea), $1, $2, $3, $4),
		(sha256(('idle' || $1::bigint)::bytea), $1, $2, $5, $6)`,
		user, now.AddDate(0, 0, -30), now.Add(-time.Second), now, now.AddDate(0, 0, -7), now.Add(time.Hour))
	require.NoError(t, err)
}

// startEnrollment starts to set up an authenticator for client's account
// through api, whose password is password, and returns the authenticator's
// secret.
func startEnrollment(t testing.TB, api *servertest.Copy, client *http.Client, password string) string {
	t.Helper()
	status, body := sendJSON(t, client, http.MethodPost, api.URL.JoinPath(totpPath).String(), `{"currentPassword":"`+password+`"}`)
	require.Equal(t, http.StatusCreated, status, "body: %s", body)
	var started struct{ Data struct{ Secret string } }
	require.NoError(t, json.Unmarshal(body, &started))
	return started.Data.Secret
}

// enrollmentTime is each request's time on a copy that a test sets up an
// authenticator on. Checking an enrollment's code hashes every backup code
// in one request, which on a busy machine, under the race detector, can
// take longer than the API's own limit (httpapi's requestTimeout). It stays
// below the server's writeTimeout, so a request that runs out still
// answers.
const enrollmentTime = 25 * time.Second

// checkEnrollmentCode proves the authenticator with secret for client's
// started enrollment through api, whose requests get [enrollmentTime], and
// returns the backup codes it shows, which wait to be saved, and the token
// that finishes the enrollment.
func checkEnrollmentCode(t testing.TB, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client, secret string) (backupCodes []string, token string) {
	t.Helper()
	status, body := sendJSON(t, client, http.MethodPost, api.URL.JoinPath(enrollmentCodePath).String(),
		`{"code":"`+deployment.AuthenticatorCode(t, secret)+`"}`)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	var checked struct {
		Data struct {
			BackupCodes []string `json:"backupCodes"`
			Token       string
		}
	}
	require.NoError(t, json.Unmarshal(body, &checked))
	return checked.Data.BackupCodes, checked.Data.Token
}

// enrollTOTP turns on two-factor authentication for client's account
// through api, whose requests get [enrollmentTime], as the web app does,
// and returns the authenticator's secret and the backup codes. client goes
// on with the session the finish gives it. The enrollment used the
// authenticator's code at the clock's time, so the next needs the clock
// moved 30 seconds on.
func enrollTOTP(t testing.TB, deployment *servertest.Deployment, api *servertest.Copy, client *http.Client, password string) (secret string, backupCodes []string) {
	t.Helper()
	secret = startEnrollment(t, api, client, password)
	backupCodes, token := checkEnrollmentCode(t, deployment, api, client, secret)
	status, body := sendJSON(t, client, http.MethodPost, api.URL.JoinPath(enrollmentFinishPath).String(), `{"token":"`+token+`"}`)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
	return secret, backupCodes
}

// heldSend is a point at which a scripted mail server waits for the test:
// the server calls wait there, and the test lets it go with release.
type heldSend struct {
	arrived chan struct{} // receives one when the server waits
	gate    chan struct{}
	release func() // lets the server go; a second call does nothing
}

// holdSend returns a [heldSend] that is released when the test ends at the
// latest, so a failed test leaves no mail server waiting.
func holdSend(t *testing.T) *heldSend {
	t.Helper()
	gate := make(chan struct{})
	held := &heldSend{arrived: make(chan struct{}, 1), gate: gate, release: sync.OnceFunc(func() { close(gate) })}
	t.Cleanup(held.release)
	return held
}

// wait tells the test that the server arrived, and returns once the test
// releases it.
func (h *heldSend) wait() {
	h.arrived <- struct{}{}
	<-h.gate
}
