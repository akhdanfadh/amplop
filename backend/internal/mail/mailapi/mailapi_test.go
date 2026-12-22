package mailapi

import (
	"log/slog"
	"testing"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
)

// discard silences request logs in tests that do not inspect them.
var discard = slog.New(slog.DiscardHandler)

// newAPI returns the kit with mail's operations registered on no services
// and no session check, for a test that reads their contract and calls none.
func newAPI() *httpapi.API {
	api := httpapi.New(discard, nil, httpapi.Options{})
	Register(api, Services{}, discard)
	return api
}

// document ends api's registration and returns its OpenAPI document.
func document(t *testing.T, api *httpapi.API) *huma.OpenAPI {
	t.Helper()
	_, err := api.OpenAPI()
	require.NoError(t, err)
	return api.Public().OpenAPI()
}
