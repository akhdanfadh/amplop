package apitests

import (
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// resetLinkRequest returns a request for a password reset link, a write
// anyone may send, which amplop's cross-origin and fetch destination
// checks refuse from another site or as a page load.
func resetLinkRequest(t *testing.T, api *servertest.Copy) *http.Request {
	t.Helper()
	request, err := http.NewRequest(http.MethodPost, api.URL.JoinPath("/api/v0/password-reset/links").String(), strings.NewReader(`{"email":"kate@example.org"}`))
	require.NoError(t, err)
	request.Header.Set("Content-Type", "application/json")
	return request
}

// The client sends the web app's Fetch Metadata headers unless a request
// sets its own: a write passes amplop's cross-origin check, and one that
// says it comes from another site, or loads a page, is refused.
func TestClientFetchHeaders(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	cases := map[string]struct {
		header, value string
		want          int
	}{
		"the web app's":         {want: http.StatusAccepted},
		"from another site":     {header: "Sec-Fetch-Site", value: "cross-site", want: http.StatusForbidden},
		"loaded as a page":      {header: "Sec-Fetch-Dest", value: "document", want: http.StatusForbidden},
		"with no source at all": {header: "Sec-Fetch-Site", value: "", want: http.StatusForbidden},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			request := resetLinkRequest(t, api)
			if c.header != "" {
				request.Header.Set(c.header, c.value)
			}

			resp, err := deployment.Client.Do(request)
			require.NoError(t, err)
			resp.Body.Close()

			assert.Equal(t, c.want, resp.StatusCode)
		})
	}
}

// A client that sends Origin and no Fetch Metadata, as a browser before
// those headers or a script may, passes amplop's cross-origin check from
// amplop's own origin only.
func TestClientOriginOnly(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	cases := map[string]struct {
		origin string
		want   int
	}{
		"amplop's own": {origin: "http://" + api.URL.Host, want: http.StatusAccepted},
		"another site": {origin: "https://example.org", want: http.StatusForbidden},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			request := resetLinkRequest(t, api)
			for _, header := range []string{"Sec-Fetch-Site", "Sec-Fetch-Mode", "Sec-Fetch-Dest"} {
				request.Header.Set(header, "")
			}
			request.Header.Set("Origin", c.origin)

			resp, err := deployment.Client.Do(request)
			require.NoError(t, err)
			resp.Body.Close()

			assert.Equal(t, c.want, resp.StatusCode)
		})
	}
}

// The client keeps the session cookie amplop sets, Secure though the
// server answers over plain http, and sends it back: Go's cookie jar
// treats a loopback address as secure, as browsers treat localhost.
func TestClientKeepsSecureCookie(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	resp := post(t, deployment.Client, api.URL.JoinPath("/api/v0/sessions").String(), `{"email":"`+servertest.MemberEmail+`","password":"`+servertest.MemberPassword+`"}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
	var secure bool
	for _, cookie := range resp.Cookies() {
		secure = secure || (cookie.Name == "__Host-amplop-session" && cookie.Secure)
	}
	require.True(t, secure, "amplop set no Secure session cookie")

	current, err := deployment.Client.Get(api.URL.JoinPath("/api/v0/sessions/current").String())
	require.NoError(t, err)

	assert.Equal(t, http.StatusOK, readAnswer(t, current).StatusCode)
}

// The client does not follow a redirect: the test reads where it leads.
func TestClientNoRedirects(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	request, err := http.NewRequest(http.MethodGet, api.URL.JoinPath("/api/v0/connected-accounts/google/callback").String()+"?state=s&code=c", nil)
	require.NoError(t, err)
	request.Header.Set("Sec-Fetch-Dest", "document")

	resp, err := deployment.Client.Do(request)
	require.NoError(t, err)
	resp.Body.Close()

	assert.Equal(t, http.StatusSeeOther, resp.StatusCode)
	assert.Equal(t, "/connected-accounts?outcome=failed", resp.Header.Get("Location"))
}
