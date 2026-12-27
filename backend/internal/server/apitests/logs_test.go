package apitests

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/mailsync"
	"amplop/internal/server/servertest"
)

// The deployment's logs hold every copy's lines in amplop's text format,
// and each copy has stopped once its test ends.
func TestLogs(t *testing.T) {
	t.Parallel()
	var deployment *servertest.Deployment
	var api *servertest.Copy

	t.Run("deployment", func(t *testing.T) {
		deployment = servertest.NewDeployment(t, servertest.Options{})
		api = deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
		resp, err := deployment.Client.Get(api.URL.JoinPath("/api/v0/health").String())
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	})
	logs := deployment.Logs()

	assert.Regexp(t, `level=INFO msg=request method=GET path=/api/v0/health status=200 .*request_id=`, logs)
	assert.Contains(t, logs, `msg="DBOS launched"`)
	assert.Contains(t, logs, `msg="shutting down HTTP server"`)
	resp, err := http.Get(api.URL.JoinPath("/api/v0/health").String())
	if err == nil {
		resp.Body.Close()
	}
	assert.Error(t, err, "the copy still answers after its test ended")
}

// A copy's logs hold its own lines only; the deployment's hold every
// copy's.
func TestCopyLogs(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	copies := map[string]*servertest.Copy{
		"/api/v0/setup":        deployment.StartCopy(t, servertest.CopyOptions{}),
		"/api/v0/registration": deployment.StartCopy(t, servertest.CopyOptions{}),
	}
	// Each copy answers one path the other does not.
	for path, c := range copies {
		resp, err := deployment.Client.Get(c.URL.JoinPath(path).String())
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, readAnswer(t, resp).StatusCode)
	}
	asked := func(path string) string { return "msg=request method=GET path=" + path + " " }

	for path, c := range copies {
		for other := range copies {
			if other != path {
				assert.NotContains(t, c.Logs(), asked(other), "a copy's logs hold another's request")
			}
		}
		assert.Contains(t, c.Logs(), asked(path))
		assert.Contains(t, deployment.Logs(), asked(path))
	}
}

// loggedCause returns the err of the only request line in logs whose
// request was answered with problem, or "" when it has none. A quote inside
// it stays escaped, as the text format writes it.
func loggedCause(t testing.TB, logs, problem string) string {
	t.Helper()
	var requests []string
	for _, line := range logLines(logs, " msg=request ") {
		if strings.Contains(line, " problem="+problem+" ") {
			requests = append(requests, line)
		}
	}
	require.Len(t, requests, 1, "logs: %s", logs)
	_, cause, _ := strings.Cut(requests[0], " err=")
	cause, _, _ = strings.Cut(cause, " request_id=")
	return strings.Trim(cause, `"`)
}

// aboutToSend is a request a test sends next: to path under api's address,
// with client, signed in as the member with that ID, or 0 for no one.
type aboutToSend struct {
	api    *servertest.Copy
	client *http.Client
	path   string
	member int64
}

// A request answered with a problem has a line that names it, and the
// member when the operation needs a session and one was found. One a limit
// refused is a warning that also says how long to wait and which client it
// was.
func TestRefusedRequestLog(t *testing.T) {
	t.Parallel()
	const membersPath = "/api/v0/members"
	cases := map[string]struct {
		given  func(t *testing.T) aboutToSend
		method string
		status int
		level  string
		// fields are the line's own after its duration, as a pattern; %d
		// stands for the member's ID.
		fields string
	}{
		"a session that is gone": {
			given: func(t *testing.T) aboutToSend {
				deployment := servertest.NewDeployment(t, servertest.Options{})
				api := deployment.StartCopy(t, servertest.CopyOptions{})
				client := servertest.NewClient(t)
				client.Jar.SetCookies(api.URL, []*http.Cookie{{Name: sessionCookieName, Value: "gone"}})
				return aboutToSend{api: api, client: client, path: membersPath}
			},
			method: http.MethodGet, status: http.StatusUnauthorized,
			level: "INFO", fields: `problem=unauthenticated`,
		},
		"an administrator's operation, asked by a member": {
			given: func(t *testing.T) aboutToSend {
				deployment := servertest.NewDeployment(t, servertest.Options{})
				api := deployment.StartCopy(t, servertest.CopyOptions{})
				return aboutToSend{api, deployment.Member(t), membersPath, memberID(t, deployment, servertest.MemberEmail)}
			},
			method: http.MethodGet, status: http.StatusForbidden,
			level: "INFO", fields: `problem=forbidden user_id=%d`,
		},
		"an administrator without two-factor authentication": {
			given: func(t *testing.T) aboutToSend {
				deployment, api, admin := adminWithoutTOTP(t)
				return aboutToSend{api, admin, membersPath, memberID(t, deployment, firstAdminEmail)}
			},
			method: http.MethodGet, status: http.StatusForbidden,
			level: "INFO", fields: `problem=totp-required user_id=%d`,
		},
		"a connected account that is not there": {
			given: func(t *testing.T) aboutToSend {
				deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
				api := deployment.StartCopy(t, servertest.CopyOptions{})
				return aboutToSend{api, deployment.Member(t), connectedAccountsPath + "/1/sync", memberID(t, deployment, servertest.MemberEmail)}
			},
			method: http.MethodPost, status: http.StatusNotFound,
			level: "INFO", fields: `problem=connected-account-not-found user_id=%d`,
		},
		"a second sync within the limit's window": {
			given: func(t *testing.T) aboutToSend {
				deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &accountsSeed})
				api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
				member := deployment.Member(t)
				require.Equal(t, "connected", connectAs(t, deployment, api, member, connectedAccountsPath+"/google", "alex@example.com"))
				deployment.WaitForJobs(t)
				account := listAccounts(t, api, member)[0].ID
				require.Equal(t, http.StatusAccepted, requestSync(t, api, member, account).StatusCode)
				deployment.WaitForJobs(t)
				path := connectedAccountsPath + "/" + strconv.FormatInt(account, 10) + "/sync"
				return aboutToSend{api, member, path, memberID(t, deployment, servertest.MemberEmail)}
			},
			method: http.MethodPost, status: http.StatusTooManyRequests,
			level: "WARN", fields: `problem=sync-throttled user_id=%d wait=` + mailsync.RequestWindow.String() + ` client=127\.0\.0\.1/32`,
		},
		"a flood of requests that need no session": {
			given: func(t *testing.T) aboutToSend {
				deployment := servertest.NewDeployment(t, servertest.Options{})
				api := deployment.StartCopy(t, servertest.CopyOptions{})
				path := flood(t, api)
				return aboutToSend{api: api, client: servertest.NewClient(t), path: path}
			},
			method: http.MethodPost, status: http.StatusTooManyRequests,
			// The wait is the Retry-After that TestSharedProblems expects.
			level: "WARN", fields: `problem=too-many-requests wait=1s client=127\.0\.0\.1/32`,
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a request the server will refuse.
			ask := c.given(t)
			body := ""
			if c.method == http.MethodPost {
				body = "{}"
			}

			// When its client sends it.
			status, answered := sendRequest(t, ask.client, jsonRequest(t, c.method, ask.api.URL.JoinPath(ask.path).String(), body))

			// Then its line says what refused it, and holds nothing more.
			require.Equal(t, c.status, status, string(answered))
			line := fmt.Sprintf(`level=%s msg=request method=%s path=%s status=%d duration=\S+ `, c.level, c.method, ask.path, c.status)
			line += strings.Replace(c.fields, "%d", strconv.FormatInt(ask.member, 10), 1) + ` request_id=\S+\n`
			assert.Regexp(t, line, ask.api.Logs())
		})
	}
}
