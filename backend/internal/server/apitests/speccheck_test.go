package apitests

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// editAnswers is a RoundTripper that sends each request with
// [http.DefaultTransport] and changes the answer before the caller sees
// it: editBody changes the body's JSON, and edit the rest.
type editAnswers struct {
	editBody func(body map[string]any)
	edit     func(*http.Response)
}

func (e editAnswers) RoundTrip(r *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(r)
	if err != nil {
		return resp, err
	}
	if e.editBody != nil {
		data, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil {
			return nil, err
		}
		var body map[string]any
		if err := json.Unmarshal(data, &body); err == nil {
			e.editBody(body)
			data, _ = json.Marshal(body)
		}
		resp.Body = io.NopCloser(bytes.NewReader(data))
		resp.ContentLength = int64(len(data))
		resp.Header.Del("Content-Length")
	}
	if e.edit != nil {
		e.edit(resp)
	}
	return resp, nil
}

// An answer that breaks the API spec fails the test, and the answer still
// reaches it; a real answer, untouched, passes. Each case changes a real
// answer between the server and the check.
func TestSpecCheck(t *testing.T) {
	t.Parallel()

	// Given an administrator, and a member with a Gmail account whose one
	// message, with an HTML body, is synchronized.
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &googleSeed})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin, member := deployment.Admin(t), deployment.Member(t)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	var list struct {
		Data struct{ Conversations []struct{ ID string } }
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/conversations").String()+"?place=inbox", http.StatusOK, &list)
	require.Len(t, list.Data.Conversations, 1)
	conversation := "/api/v0/conversations/" + list.Data.Conversations[0].ID
	var detail struct {
		Data struct{ Messages []struct{ ID string } }
	}
	getJSON(t, member, api.URL.JoinPath(conversation).String(), http.StatusOK, &detail)
	require.Len(t, detail.Data.Messages, 1)
	var content struct {
		Data struct{ Bodies []struct{ Type, URL string } }
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/messages", detail.Data.Messages[0].ID, "content").String(), http.StatusOK, &content)
	require.Len(t, content.Data.Bodies, 1)
	require.Equal(t, "html", content.Data.Bodies[0].Type)
	htmlBody := content.Data.Bodies[0].URL

	// A flood of registration requests from one client gets a 429 after
	// 20, before any database work.
	flood := func(t *testing.T) {
		for range 20 {
			resp := post(t, deployment.Client, api.URL.JoinPath("/api/v0/registration/links").String(), `{"email":"kate@example.org"}`)
			require.Equal(t, http.StatusConflict, resp.StatusCode)
		}
	}

	// A page, as the web app's server would send one, in place of the
	// server's answer.
	page := func(resp *http.Response) {
		resp.StatusCode = http.StatusOK
		resp.Header.Set("Content-Type", "text/html; charset=utf-8")
	}

	cases := map[string]struct {
		before   func(t *testing.T)
		client   *http.Client // the administrator when nil
		dest     string       // Sec-Fetch-Dest, the web app's when empty
		method   string
		path     string
		query    string
		body     string
		expect   int // a status the request expects ([servertest.ExpectStatus]); 0 for none
		editBody func(body map[string]any)
		edit     func(*http.Response)
		status   int    // what the test sees
		failure  string // in the check's failure; empty for none
	}{
		"untouched": {
			method: http.MethodGet, path: "/api/v0/sessions",
			status: http.StatusOK,
		},
		"an HTML body, untouched": {
			client: member, dest: "iframe",
			method: http.MethodGet, path: htmlBody,
			status: http.StatusOK,
		},
		"a null list": {
			method: http.MethodGet, path: "/api/v0/sessions",
			editBody: func(body map[string]any) { body["data"].(map[string]any)["sessions"] = nil },
			status:   http.StatusOK, failure: "Value is not nullable",
		},
		"an id that is not a uuid": {
			method: http.MethodGet, path: "/api/v0/sessions",
			editBody: func(body map[string]any) {
				body["data"].(map[string]any)["sessions"].([]any)[0].(map[string]any)["id"] = "nope"
			},
			status: http.StatusOK, failure: "uuid",
		},
		"a uri that is not absolute": {
			client: member,
			method: http.MethodGet, path: conversation,
			editBody: func(body map[string]any) { body["data"].(map[string]any)["providerUrl"] = "/mail/u/0" },
			status:   http.StatusOK, failure: "uri",
		},
		"a 429 without Retry-After": {
			before: flood,
			method: http.MethodPost, path: "/api/v0/registration/links", body: `{"email":"kate@example.org"}`,
			edit:   func(resp *http.Response) { resp.Header.Del("Retry-After") },
			status: http.StatusTooManyRequests, failure: "Retry-After",
		},
		"a wrong content type": {
			method: http.MethodGet, path: "/api/v0/sessions/current",
			edit:   func(resp *http.Response) { resp.Header.Set("Content-Type", "text/plain") },
			status: http.StatusOK, failure: "text/plain",
		},
		"a broken problem in a 404": {
			method: http.MethodGet, path: "/api/v0/no-such-thing",
			editBody: func(body map[string]any) { delete(body, "title") },
			status:   http.StatusNotFound, failure: "title",
		},
		"a 404 problem naming another status": {
			method: http.MethodGet, path: "/api/v0/no-such-thing",
			editBody: func(body map[string]any) { body["status"] = 500 },
			status:   http.StatusNotFound, failure: "status member is 500",
		},
		"an operation's problem naming another status": {
			client: member,
			method: http.MethodGet, path: "/api/v0/members",
			editBody: func(body map[string]any) { body["status"] = 401 },
			status:   http.StatusForbidden, failure: "status member is 401",
		},
		"a 200 sent as 307": {
			method: http.MethodGet, path: "/api/v0/sessions/current",
			edit:   func(resp *http.Response) { resp.StatusCode = http.StatusTemporaryRedirect },
			status: http.StatusTemporaryRedirect, failure: "does not list status 307",
		},
		"a 202 sent as 201": {
			method: http.MethodPost, path: "/api/v0/password-reset/links", body: `{"email":"kate@example.org"}`,
			edit:   func(resp *http.Response) { resp.StatusCode = http.StatusCreated },
			status: http.StatusCreated, failure: "status is not supported",
		},
		"a status the operation does not list, with a valid problem": {
			method: http.MethodGet, path: "/api/v0/sessions",
			editBody: func(body map[string]any) {
				delete(body, "data")
				body["type"], body["status"], body["title"], body["detail"] = "/api/v0/problems/session-is-current", 409, "Session is current", "Sign out instead."
			},
			edit: func(resp *http.Response) {
				resp.StatusCode = http.StatusConflict
				resp.Header.Set("Content-Type", "application/problem+json")
			},
			status: http.StatusConflict, failure: "status is not supported",
		},
		"a 303 without Location": {
			dest:   "document",
			method: http.MethodGet, path: "/api/v0/connected-accounts/google/callback", query: "state=x",
			edit:   func(resp *http.Response) { resp.Header.Del("Location") },
			status: http.StatusSeeOther, failure: `"Location"`,
		},
		"a page at a later version's address": {
			method: http.MethodGet, path: "/api/v1/sessions",
			edit:   page,
			status: http.StatusOK, failure: "text/html",
		},
		"a page at /api": {
			method: http.MethodGet, path: "/api",
			edit:   page,
			status: http.StatusOK, failure: "text/html",
		},
		"a page at /api/v0": {
			method: http.MethodGet, path: "/api/v0",
			edit:   page,
			status: http.StatusOK, failure: "text/html",
		},
		"the spec, untouched": {
			method: http.MethodGet, path: "/api/v0/openapi.json",
			status: http.StatusOK,
		},
		"a page under the spec's address": {
			method: http.MethodGet, path: "/api/v0/openapi.json/x",
			edit:   page,
			status: http.StatusOK, failure: "text/html",
		},
		"a HEAD answer, untouched": {
			method: http.MethodHead, path: "/api/v0/sessions",
			status: http.StatusMethodNotAllowed,
		},
		"a HEAD answer that is no problem": {
			method: http.MethodHead, path: "/api/v0/sessions",
			edit:   func(resp *http.Response) { resp.Header.Set("Content-Type", "text/html") },
			status: http.StatusMethodNotAllowed, failure: "text/html",
		},
		"a 500 the request does not expect": {
			method: http.MethodGet, path: "/api/v0/sessions",
			editBody: internalError, edit: asInternalError,
			status: http.StatusInternalServerError, failure: "does not expect",
		},
		"a 500 the request expects": {
			method: http.MethodGet, path: "/api/v0/sessions", expect: http.StatusInternalServerError,
			editBody: internalError, edit: asInternalError,
			status: http.StatusInternalServerError,
		},
		"a 503 without Retry-After": {
			method: http.MethodGet, path: "/api/v0/sessions",
			editBody: func(body map[string]any) {
				delete(body, "data")
				body["type"], body["status"], body["title"], body["detail"] = "/api/v0/problems/service-busy", 503, "Service busy", "The server is busy and could not finish the request in time."
			},
			edit: func(resp *http.Response) {
				resp.StatusCode = http.StatusServiceUnavailable
				resp.Header.Set("Content-Type", "application/problem+json")
			},
			status: http.StatusServiceUnavailable, failure: "Retry-After",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given a signed-in client whose answers change before the
			// check sees them.
			if c.before != nil {
				c.before(t)
			}
			signedIn := admin
			if c.client != nil {
				signedIn = c.client
			}
			var status int

			// When it sends the request.
			check := record(t, func(t testing.TB) {
				client := &http.Client{
					Jar:       signedIn.Jar,
					Transport: servertest.SpecCheck(t, editAnswers{editBody: c.editBody, edit: c.edit}),
					CheckRedirect: func(*http.Request, []*http.Request) error {
						return http.ErrUseLastResponse
					},
				}
				target := api.URL.JoinPath(c.path)
				target.RawQuery = c.query
				request, err := http.NewRequest(c.method, target.String(), strings.NewReader(c.body))
				require.NoError(t, err)
				if c.expect != 0 {
					request = servertest.ExpectStatus(request, c.expect)
				}
				request.Header.Set("Content-Type", "application/json")
				request.Header.Set("Sec-Fetch-Site", "same-origin")
				if c.dest != "" {
					request.Header.Set("Sec-Fetch-Dest", c.dest)
				}
				resp, err := client.Do(request)
				require.NoError(t, err)
				resp.Body.Close()
				status = resp.StatusCode
			})

			// Then the check fails it, naming what broke, and the answer
			// reaches the test as changed.
			assert.Equal(t, c.status, status)
			if c.failure == "" {
				assert.False(t, check.Failed(), check.Messages())
				return
			}
			assert.True(t, check.Failed(), "the check passed an answer that breaks the spec")
			assert.Contains(t, check.Messages(), c.failure)
		})
	}
}

// internalError makes body the problem amplop answers for an error no
// handler mapped.
func internalError(body map[string]any) {
	clear(body)
	body["type"], body["status"], body["title"], body["detail"] = "/api/v0/problems/internal-error", 500, "Internal error", "Something went wrong on our side."
}

// asInternalError makes resp a problem of status 500, as amplop answers
// an error no handler mapped.
func asInternalError(resp *http.Response) {
	resp.StatusCode = http.StatusInternalServerError
	resp.Header.Set("Content-Type", "application/problem+json")
}

// A request that expects a 500 lets only its own answer be one: a second
// 500 in the same test, to a request that does not expect it, still
// fails the test.
func TestExpectStatus(t *testing.T) {
	t.Parallel()

	// Given a client whose every answer turns into a 500.
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	target := api.URL.JoinPath("/api/v0/health").String()
	var statuses []int

	// When it sends a request that expects a 500, then one that does not.
	check := record(t, func(t testing.TB) {
		client := &http.Client{Transport: servertest.SpecCheck(t, editAnswers{editBody: internalError, edit: asInternalError})}
		for _, expect := range []bool{true, false} {
			request, err := http.NewRequest(http.MethodGet, target, nil)
			require.NoError(t, err)
			request.Header.Set("Sec-Fetch-Site", "same-origin")
			if expect {
				request = servertest.ExpectStatus(request, http.StatusInternalServerError)
			}
			resp, err := client.Do(request)
			require.NoError(t, err)
			statuses = append(statuses, readAnswer(t, resp).StatusCode)
		}
	})

	// Then only the second fails the test.
	assert.Equal(t, []int{http.StatusInternalServerError, http.StatusInternalServerError}, statuses)
	assert.Equal(t, 1, strings.Count(check.Messages(), "does not expect"), check.Messages())
}
