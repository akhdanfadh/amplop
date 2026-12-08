package server

import (
	"log/slog"

	"amplop/internal/identity/identityapi"
	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/mailapi"
)

// newAPI returns the whole API: the kit, then each area's operations.
// Identity comes first: the contract lists tags in this order.
func newAPI(logger *slog.Logger, identity identityapi.Services, mail mailapi.Services, options httpapi.Options) *httpapi.API {
	api := httpapi.New(logger, identity.Checker(), options)
	identityapi.Register(api, identity)
	mailapi.Register(api, mail, logger)
	return api
}

// Contract returns the API's OpenAPI document as amplop export writes it.
// It needs no database and no settings: registering an operation calls no
// service.
func Contract(logger *slog.Logger) ([]byte, error) {
	return newAPI(logger, identityapi.Services{}, mailapi.Services{}, httpapi.Options{}).OpenAPI()
}
