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

// document returns the OpenAPI document of mail's operations. Registering
// calls no service, so it passes none.
func document(t *testing.T) *huma.OpenAPI {
	t.Helper()
	api := httpapi.New(discard, nil, httpapi.Options{})
	Register(api, nil, nil, nil, nil, nil, nil, nil, discard)
	_, err := api.OpenAPI()
	require.NoError(t, err)
	return api.Public().OpenAPI()
}
