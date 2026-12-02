package apitests

import (
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"uuid"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/require"

	amplopdbos "amplop/internal/dbos"
	"amplop/internal/googleemulator"
	"amplop/internal/servertest"
	"amplop/internal/smtptest"
	"amplop/internal/systememail"
)

// resetLinkWorkflow names the job a password reset request saves.
const resetLinkWorkflow = "amplop.password-reset-link"

// scheduleOf returns the name of the schedule that starts workflow, e.g.
// the hourly cleanup's for "amplop.cleanup".
func scheduleOf(t testing.TB, workflow string) string {
	t.Helper()
	for _, spec := range amplopdbos.Schedules() {
		if spec.WorkflowName == workflow {
			return spec.ScheduleName
		}
	}
	require.FailNow(t, "no schedule starts "+workflow)
	return ""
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
// system email settings, as the administrator admin, and returns it.
func useMailServer(t *testing.T, app *servertest.App, admin *http.Client) *smtptest.Server {
	t.Helper()
	mail := &smtptest.Server{Security: systememail.SecurityNone}
	settings := mail.Start(t)
	body := `{"host":"127.0.0.1","port":` + strconv.Itoa(settings.Port) + `,"security":"none","fromAddress":"amplop@example.com","fromName":"amplop"}`
	resp := put(t, admin, app.URL.JoinPath("/api/v0/system-email").String(), body)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	return mail
}

// askResetLink asks for a password reset link for email, as the web app
// does, which saves a job for a worker.
func askResetLink(t *testing.T, app *servertest.App, email string) {
	t.Helper()
	resp := post(t, app.Client, app.URL.JoinPath("/api/v0/password-reset/links").String(), `{"email":"`+email+`"}`)
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
}

// runStatus returns the status of the only run of workflow.
func runStatus(t *testing.T, app *servertest.App, workflow string) dbos.WorkflowStatus {
	t.Helper()
	runs, err := dbos.ListWorkflows(app.Jobs(t), dbos.WithFilterName(workflow))
	require.NoError(t, err)
	require.Len(t, runs, 1)
	return runs[0]
}

// connectGmail connects the seed's account for member, as a browser does
// through Google's consent page, and returns the account's ID.
func connectGmail(t *testing.T, app *servertest.App, member *http.Client) int64 {
	t.Helper()

	// Ask amplop for Google's consent page, and agree there.
	resp, err := member.Post(app.URL.JoinPath("/api/v0/connected-accounts/google").String(), "application/json", nil)
	require.NoError(t, err)
	var started struct{ Data struct{ URL string } }
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&started))
	resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)
	back := app.Gmail.Consent(t, started.Data.URL, "alex@example.com")

	// Follow Google's redirect back to amplop, as a page load.
	callback := app.URL.JoinPath(back.Path)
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
	getJSON(t, member, app.URL.JoinPath("/api/v0/connected-accounts").String(), http.StatusOK, &accounts)
	require.Len(t, accounts.Data.Accounts, 1)
	return accounts.Data.Accounts[0].ID
}

// conversationSubjects returns the subject of each of member's
// conversations in place, one per message, e.g. place inbox.
func conversationSubjects(t *testing.T, app *servertest.App, member *http.Client, place string) []string {
	t.Helper()
	var list struct {
		Data struct {
			Conversations []struct {
				Subject      string
				MessageCount int `json:"messageCount"`
			}
		}
	}
	getJSON(t, member, app.URL.JoinPath("/api/v0/conversations").String()+"?place="+place, http.StatusOK, &list)
	subjects := []string{}
	for _, c := range list.Data.Conversations {
		for range c.MessageCount {
			subjects = append(subjects, c.Subject)
		}
	}
	return subjects
}

// messageStatus returns the status of member's outgoing message id.
func messageStatus(t *testing.T, app *servertest.App, member *http.Client, id uuid.UUID) string {
	t.Helper()
	var message struct{ Data struct{ Status string } }
	getJSON(t, member, app.URL.JoinPath("/api/v0/outgoing-messages", id.String()).String(), http.StatusOK, &message)
	return message.Data.Status
}

// googleSeed is a Google account with one message in its inbox.
var googleSeed = googleemulator.Seed{
	Users: []googleemulator.User{{Email: "alex@example.com", Name: "Alex"}},
	Messages: []googleemulator.Message{{
		ID: "m1", Mailbox: "alex@example.com", From: "Blair <blair@example.com>",
		Subject: "Hello", Body: "Hi Alex", HTML: "<p>Hi Alex</p>",
	}},
}
