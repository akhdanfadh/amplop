package httpapi

import (
	"net/http"
	"net/http/httptest"
	"regexp"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A copy that is not ready serves the web app's files as a ready one does,
// so a browser can load the app and wait there, and its API alone answers
// 503 updating.
func TestUpdatingWebApp(t *testing.T) {
	// Given a copy that is not ready, with a web app.
	a := New(discard, nil, Options{Updating: true})
	a.ServeWebApp(testBuild(t))
	handler := a.Handler()

	for name, c := range map[string]struct {
		path   string
		status int
		body   string // a part of the answer's
	}{
		"a page of the app is served":        {"/security", http.StatusOK, testShell},
		"a file of the app is served":        {"/assets/index-BrBO-kCw.js", http.StatusOK, "page"},
		"a file the app lacks is not found":  {"/missing.png", http.StatusNotFound, ProblemPrefix + "not-found"},
		"an API address is not handled":      {"/api/v0/session", http.StatusServiceUnavailable, ProblemPrefix + "updating"},
		"an unknown API address is no page":  {"/api/v1/nope", http.StatusServiceUnavailable, ProblemPrefix + "updating"},
		"the API's root is no page":          {"/api", http.StatusServiceUnavailable, ProblemPrefix + "updating"},
		"a path like the API's is the app's": {"/apiary", http.StatusOK, testShell},
	} {
		t.Run(name, func(t *testing.T) {
			// When
			response := httptest.NewRecorder()
			handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, c.path, nil))

			// Then
			require.Equal(t, c.status, response.Code)
			assert.Contains(t, response.Body.String(), c.body)
		})
	}
}

// A copy that is not ready and whose build has no web app answers 404
// outside /api, as when it is ready: no answer comes there later.
func TestUpdatingNoWebApp(t *testing.T) {
	// Given
	handler := New(discard, nil, Options{Updating: true}).Handler()

	// When
	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/security", nil))

	// Then
	require.Equal(t, http.StatusNotFound, response.Code)
	assert.Contains(t, response.Body.String(), ProblemPrefix+"not-found")
}

// The page a copy that is not ready sends for a page load asks an address
// that says yes once the copy is ready: with another one it would wait for
// good.
func TestUpdatingPageAsks(t *testing.T) {
	// Given the address in the page's script.
	load := httptest.NewRequest(http.MethodGet, "/api/v0/connected-accounts/google/callback", nil)
	load.Header.Set("Sec-Fetch-Dest", FetchDestDocument)
	page := httptest.NewRecorder()
	New(discard, nil, Options{Updating: true}).Handler().ServeHTTP(page, load)
	asked := regexp.MustCompile(`fetch\("([^"]+)"`).FindStringSubmatch(page.Body.String())
	require.NotNil(t, asked, "the page asks nothing")

	// When a copy that is ready is asked there.
	question := httptest.NewRequest(http.MethodGet, asked[1], nil)
	question.Header.Set("Sec-Fetch-Dest", "empty") // what a browser sends for fetch()
	response := httptest.NewRecorder()
	New(discard, nil, Options{}).Handler().ServeHTTP(response, question)

	// Then
	assert.Equal(t, http.StatusOK, response.Code, asked[1])
}
