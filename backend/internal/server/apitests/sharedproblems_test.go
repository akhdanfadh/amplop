package apitests

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// The server answers each status sent from outside an operation's own
// handler, and an unknown route's, as the API spec documents it: the spec
// check every client runs finds the status listed, and the operation's
// examples at that status include the answer's problem type. [TestAccess]
// holds the access refusals, on every operation.
func TestSharedProblems(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})

	// Clients on the test's copy, signed in as no one or as the member.
	anyone := func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
		return deployment, api, servertest.NewClient(t)
	}
	member := func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
		return deployment, api, deployment.Member(t)
	}

	// Anyone, on a deployment and copy of the case's own, for a case that
	// breaks them.
	anyoneOnOwn := func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
		own := servertest.NewDeployment(t, servertest.Options{})
		return own, own.StartCopy(t, servertest.CopyOptions{}), servertest.NewClient(t)
	}

	// The member on a deployment of the case's own, on a copy whose
	// requests get 50ms, while the test holds the sessions table, which the
	// session check reads: the request's query waits for it until its time
	// runs out.
	memberWhileSessionsHeld := func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client) {
		own := servertest.NewDeployment(t, servertest.Options{})
		ownAPI := own.StartCopy(t, servertest.CopyOptions{RequestTimeout: 50 * time.Millisecond})
		client := own.Member(t)
		tx, err := own.DB.Begin(t.Context())
		require.NoError(t, err)
		// The test's context has ended by the time cleanups run.
		t.Cleanup(func() { assert.NoError(t, tx.Rollback(context.Background())) })
		_, err = tx.Exec(t.Context(), "LOCK TABLE transient.sessions IN ACCESS EXCLUSIVE MODE")
		require.NoError(t, err)
		return own, ownAPI, client
	}

	cases := map[string]struct {
		// client returns the deployment and the copy the case asks, and the
		// client it asks with.
		client func(t *testing.T) (*servertest.Deployment, *servertest.Copy, *http.Client)
		// before, if set, runs on that deployment and copy before the
		// request.
		before     func(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy)
		method     string
		path       string
		body       string
		header     map[string]string // over the web app's fetch() headers
		status     int
		typ        string // the problem's type; empty for an answer that is none
		retryAfter string // the Retry-After header, if the answer has one
	}{
		"an unreadable body": {
			client: anyone, method: http.MethodPost, path: "/api/v0/sessions", body: `{"email":`,
			status: http.StatusBadRequest, typ: "invalid-request",
		},
		"a body too large": {
			client: anyone, method: http.MethodPost, path: "/api/v0/sessions", body: `{"email":"` + strings.Repeat("x", 1<<20) + `"}`,
			status: http.StatusRequestEntityTooLarge, typ: "request-too-large",
		},
		"a body not sent as JSON": {
			client: anyone, method: http.MethodPost, path: "/api/v0/sessions", body: `{}`,
			header: map[string]string{"Content-Type": "text/plain"},
			status: http.StatusUnsupportedMediaType, typ: "unsupported-media-type",
		},
		"a body field its schema refuses": {
			client: anyone, method: http.MethodPost, path: "/api/v0/sessions", body: `{}`,
			status: http.StatusUnprocessableEntity, typ: "validation-error",
		},
		"a path parameter its schema refuses": {
			client: member, method: http.MethodGet, path: "/api/v0/conversations/nope",
			status: http.StatusUnprocessableEntity, typ: "validation-error",
		},
		"a query parameter its schema refuses": {
			client: member, method: http.MethodGet, path: "/api/v0/conversations?limit=nope",
			status: http.StatusUnprocessableEntity, typ: "validation-error",
		},
		"a write from another site": {
			client: anyone, method: http.MethodPost, path: "/api/v0/sessions", body: `{}`,
			header: map[string]string{"Sec-Fetch-Site": "cross-site"},
			status: http.StatusForbidden, typ: "cross-origin-request",
		},
		"a browser loading an image": {
			client: anyone, method: http.MethodGet, path: "/api/v0/health",
			header: map[string]string{"Sec-Fetch-Dest": "image"},
			status: http.StatusForbidden, typ: "fetch-destination-refused",
		},
		"a flood": {
			client: anyone,
			before: func(t *testing.T, _ *servertest.Deployment, api *servertest.Copy) {
				flood(t, api)
			},
			method: http.MethodPost, path: "/api/v0/email-verifications/redeem", body: `{}`,
			status: http.StatusTooManyRequests, typ: "too-many-requests", retryAfter: "1",
		},
		"an unknown address": {
			client: anyone, method: http.MethodGet, path: "/api/v0/no-such-thing",
			status: http.StatusNotFound, typ: "not-found",
		},
		"a method an address does not take": {
			client: anyone, method: http.MethodPut, path: "/api/v0/health", body: `{}`,
			status: http.StatusMethodNotAllowed, typ: "method-not-allowed",
		},
		// A state no flow started still lands on the web app's page, as
		// any input does: the operation refuses no parameter.
		"Google's redirect": {
			client: anyone, method: http.MethodGet, path: "/api/v0/connected-accounts/google/callback?state=x",
			header: map[string]string{"Sec-Fetch-Dest": "document"},
			status: http.StatusSeeOther,
		},
		"an unexpected failure": {
			client: anyoneOnOwn,
			// Registration's settings are gone.
			before: func(t *testing.T, deployment *servertest.Deployment, _ *servertest.Copy) {
				_, err := deployment.DB.Exec(t.Context(), "ALTER TABLE registration RENAME TO registration_gone")
				require.NoError(t, err)
			},
			method: http.MethodGet, path: "/api/v0/registration",
			status: http.StatusInternalServerError, typ: "internal-error",
		},
		// 50ms rounds up to a second; amplop's own time would say 10.
		"a request that runs out of time": {
			client: memberWhileSessionsHeld, method: http.MethodGet, path: "/api/v0/sessions",
			status: http.StatusServiceUnavailable, typ: "service-busy", retryAfter: "1",
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			// Given a deployment and copy in the case's state.
			deployment, api, client := c.client(t)
			if c.before != nil {
				c.before(t, deployment, api)
			}
			request, err := http.NewRequestWithContext(t.Context(), c.method, api.URL.String()+c.path, strings.NewReader(c.body))
			require.NoError(t, err)
			// The case's status is what the request expects, a 500 included.
			request = servertest.ExpectStatus(request, c.status)
			request.Header.Set("Content-Type", "application/json")
			for name, value := range c.header {
				request.Header.Set(name, value)
			}

			// When the client sends the request.
			resp, err := client.Do(request)
			require.NoError(t, err)
			body, err := io.ReadAll(resp.Body)
			require.NoError(t, err)
			require.NoError(t, resp.Body.Close())

			// Then the copy answers the case's status, which the client's
			// spec check found listed, with a problem the operation
			// documents there.
			require.Equal(t, c.status, resp.StatusCode, "body: %s", body)
			if c.retryAfter != "" {
				assert.Equal(t, c.retryAfter, resp.Header.Get("Retry-After"))
			}
			if c.typ == "" {
				return
			}
			var problem struct{ Type string }
			require.NoError(t, json.Unmarshal(body, &problem))
			assert.Equal(t, "/api/v0/problems/"+c.typ, problem.Type)
			if c.status == http.StatusNotFound || c.status == http.StatusMethodNotAllowed {
				// No operation takes the request, so none documents it.
				return
			}
			listed, err := servertest.ListedProblemTypes(request, c.status)
			require.NoError(t, err)
			assert.Contains(t, listed, problem.Type, "the operation's examples at %d", c.status)
		})
	}
}

// The problem types an operation lists at a status are its examples'
// there, shared ones included; at a status it does not list there are
// none.
func TestListedProblemTypes(t *testing.T) {
	t.Parallel()
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://127.0.0.1/api/v0/health", nil)
	require.NoError(t, err)

	refused, err := servertest.ListedProblemTypes(request, http.StatusForbidden)
	require.NoError(t, err)
	conflict, err := servertest.ListedProblemTypes(request, http.StatusConflict)
	require.NoError(t, err)

	assert.Equal(t, []string{"/api/v0/problems/fetch-destination-refused"}, refused)
	assert.Empty(t, conflict)
}

// flood sends api one public write again and again until its client's limit
// refuses one, and returns the write's path. The test's clock never refills
// that limit, so every later one is refused too.
func flood(t *testing.T, api *servertest.Copy) string {
	t.Helper()
	const path = "/api/v0/email-verifications/redeem"
	client := servertest.NewClient(t)
	target := api.URL.JoinPath(path).String()
	// The bound fails a limit that never refuses, instead of looping.
	for sent := 1; post(t, client, target, `{}`).StatusCode != http.StatusTooManyRequests; sent++ {
		require.Less(t, sent, 1000, "the limit refused no request")
	}
	return path
}
