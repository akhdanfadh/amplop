package server

import (
	"log/slog"
	"net/url"

	"amplop/internal/identity"
	"amplop/internal/identity/systememail/smtp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/mail"
	"amplop/internal/mail/messagecontent/s3"
	"amplop/internal/mail/provider/google"
	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// newAPI returns the whole API: the kit, then each area's operations.
// Identity comes first: the contract lists tags in this order.
func newAPI(logger *slog.Logger, identityArea *identity.Area, mailArea *mail.Area, options httpapi.Options) *httpapi.API {
	api := httpapi.New(logger, identityArea.Checker(), options)
	identityArea.MountAPI(api)
	mailArea.MountAPI(api)
	return api
}

// Contract returns the API's OpenAPI document as amplop export-openapi writes it.
// It builds both areas as [Run] does, but with no database and no setting
// behind them, and with connectors that never connect. Without settings
// Gmail is not configured, which changes no operation: each is registered
// either way.
//
// DESIGN: building an area and mounting its operations do no I/O, so
// export-openapi needs no running service, and runs the same building code as
// amplop start.
func Contract(logger *slog.Logger) ([]byte, error) {
	identityArea := identity.New(nil, nil, nil, 0, nil, sensitive.Text{}, smtp.NewSender("", microtime.Now), microtime.Now, logger)
	// s3.New reads its endpoint, so it gets an empty one in place of nil.
	mailArea := mail.New(nil, nil, nil, google.New(google.Settings{}, microtime.Now),
		s3.New(s3.Settings{Endpoint: &url.URL{}}), meilisearch.New(meilisearch.Settings{}), microtime.Now, logger)
	return newAPI(logger, identityArea, mailArea, httpapi.Options{}).OpenAPI()
}
