package server

import (
	"log/slog"

	"amplop/internal/identity/identityapi"
	"amplop/internal/infra/httpapi"
)

// newAPI returns the whole API: the kit, then each area's operations.
// Identity comes first: the contract lists tags in this order.
func newAPI(logger *slog.Logger, identity identityapi.Services, services httpapi.Services) *httpapi.API {
	api := httpapi.New(logger, identity.Checker(), services)
	identityapi.Register(api, identity)
	return api
}

// Contract returns the API's OpenAPI document as amplop export writes it.
// It needs no database and no settings: registering an operation calls no
// service.
func Contract(logger *slog.Logger) ([]byte, error) {
	return newAPI(logger, identityapi.Services{}, httpapi.Services{}).OpenAPI()
}
