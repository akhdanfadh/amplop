package httpapi

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// fetchDestAPI adds test operations: one with the default destinations,
// one tagged [TagRedirects], one listing an iframe, and one that needs a
// session.
func fetchDestAPI() *API {
	a := New(discard, Services{Session: &fakeSessions{}})
	ok := func(context.Context, *struct{}) (*Output[healthStatus], error) {
		return Data(healthStatus{Status: "ok"}), nil
	}
	huma.Register(a.Public(), huma.Operation{OperationID: "testDefault", Method: http.MethodGet, Path: "/test-default"}, ok)
	huma.Register(a.Public(), huma.Operation{OperationID: "testRedirect", Method: http.MethodGet, Path: "/test-redirect", Tags: []string{TagRedirects}}, ok)
	huma.Register(a.Public(), huma.Operation{OperationID: "testFrame", Method: http.MethodGet, Path: "/test-frame", Metadata: map[string]any{
		FetchDestKey: []string{FetchDestIframe},
	}}, ok)
	huma.Register(a.Member(), huma.Operation{OperationID: "testMember", Method: http.MethodGet, Path: "/test-member"}, ok)
	return a
}

// An operation answers only the kinds of browser request it lists, so a
// message body's <img> cannot load an API operation as an image.
func TestFetchDest(t *testing.T) {
	cases := []struct {
		path, dest string
		code       int
	}{
		{"/test-default", FetchDestEmpty, http.StatusOK},
		// Not a browser, or one without Fetch Metadata.
		{"/test-default", "", http.StatusOK},
		{"/test-default", FetchDestImage, http.StatusForbidden},
		{"/test-default", FetchDestDocument, http.StatusForbidden},
		{"/test-default", FetchDestIframe, http.StatusForbidden},
		{"/test-redirect", FetchDestDocument, http.StatusOK},
		{"/test-redirect", FetchDestEmpty, http.StatusForbidden},
		{"/test-redirect", FetchDestImage, http.StatusForbidden},
		{"/test-frame", FetchDestIframe, http.StatusOK},
		{"/test-frame", FetchDestEmpty, http.StatusForbidden},
		// Refused before the access check, which would answer 401.
		{"/test-member", FetchDestImage, http.StatusForbidden},
	}
	api := fetchDestAPI()
	for _, c := range cases {
		t.Run(c.path+" "+c.dest, func(t *testing.T) {
			request := httptest.NewRequest(http.MethodGet, Prefix+c.path, nil)
			if c.dest != "" {
				request.Header.Set("Sec-Fetch-Dest", c.dest)
			}
			response := httptest.NewRecorder()

			api.Handler().ServeHTTP(response, request)

			require.Equal(t, c.code, response.Code, response.Body.String())
			if c.code == http.StatusForbidden {
				assert.Equal(t, ProblemPrefix+"fetch-destination-refused", decodeJSON(t, response.Body.Bytes())["type"])
			}
		})
	}
}
