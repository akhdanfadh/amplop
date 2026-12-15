package httpapi

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/stretchr/testify/assert"
)

// Every answer is no-store, refusals and answers no route sends included,
// except the web app's files, which keep their own.
func TestNoStore(t *testing.T) {
	cases := []struct {
		method, path string
		sameOrigin   bool
		webAppFile   bool
	}{
		{method: http.MethodGet, path: "/api/v0/health"},
		{method: http.MethodGet, path: "/api/v0/nope"},
		{method: http.MethodGet, path: "/api/v0/docs"},
		{method: http.MethodGet, path: "/security", webAppFile: true},
		{method: http.MethodGet, path: "/assets/index-BrBO-kCw.js", webAppFile: true},
		// A 404 may be cached by default, e.g. a new asset an older copy
		// of the server lacks.
		{method: http.MethodGet, path: "/missing.png"},
		// Refused by the cross-origin check, which runs before routing.
		{method: http.MethodPost, path: Prefix + testWritePath},
		{method: http.MethodPost, path: "/security"},
		// Refused by the web app as a 405.
		{method: http.MethodPost, path: "/security", sameOrigin: true},
	}
	for _, c := range cases {
		t.Run(c.method+" "+c.path, func(t *testing.T) {
			request := httptest.NewRequest(c.method, c.path, nil)
			if c.sameOrigin {
				request.Header.Set("Origin", "http://"+request.Host)
			}
			response := httptest.NewRecorder()

			newWebAppHandler(t, testBuild(t)).ServeHTTP(response, request)

			got := response.Header().Values(cacheControlHeader)
			if c.webAppFile {
				assert.Len(t, got, 1)
				assert.NotContains(t, got, noStore)
				return
			}
			assert.Equal(t, []string{noStore}, got)
		})
	}
}
