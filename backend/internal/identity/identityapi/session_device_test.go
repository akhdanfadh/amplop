package identityapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInvalidClientAddress(t *testing.T) {
	sessions := &fakeSessions{}
	api := newAPI(discard, Services{Session: sessions})
	request := httptest.NewRequest(http.MethodPost, "/api/v0/sessions", strings.NewReader(signInHTTPBody))
	request.Header.Set("Content-Type", jsonContentType)
	request.Header.Set("Origin", "http://"+request.Host)
	request.RemoteAddr = "invalid"
	response := httptest.NewRecorder()

	api.Handler().ServeHTTP(response, request)

	require.Equal(t, http.StatusInternalServerError, response.Code)
	assert.Equal(t, "/api/v0/problems/internal-error", decodeJSON(t, response.Body.Bytes())["type"])
	assert.Zero(t, sessions.calls)
	assert.Empty(t, response.Result().Cookies())
}
