package identityapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/registration"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
)

const (
	registrationPath         = "/registration"
	registrationSettingsPath = registrationPath + "/settings"
	registrationLinksPath    = registrationPath + "/links"
	registrationRedeemPath   = registrationLinksPath + "/redeem"
)

type registrationHandler struct {
	sessions *session.Service
	service  *registration.Service
}

func registerRegistration(api *httpapi.API, sessions *session.Service, service *registration.Service) {
	handler := registrationHandler{sessions: sessions, service: service}

	registerGetRegistration(api, handler)
	registerGetRegistrationSettings(api, handler)
	registerSaveRegistrationSettings(api, handler)
	registerRequestRegistrationLink(api, handler)
	registerRedeemRegistrationLink(api, handler)
}

type registrationAvailability struct {
	Open bool `json:"open" doc:"Whether visitors can ask for a registration link now: an administrator opened registration, the system email settings in use passed a test, and amplop is not under maintenance."`
}

func registerGetRegistration(api *httpapi.API, handler registrationHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "getRegistration",
		Method:      http.MethodGet,
		Path:        registrationPath,
		Summary:     "Get Registration Status",
		Tags:        []string{tagRegistration},
		Description: "Whether visitors can ask for a registration link.",
	}, handler.handleGetRegistration)
}

func (h registrationHandler) handleGetRegistration(ctx context.Context, _ *struct{}) (*httpapi.Output[registrationAvailability], error) {
	// Paused reads as closed here: visitors cannot ask for a link, though a
	// link already delivered still works.
	available, err := h.service.Available(ctx)
	if err != nil {
		return nil, err
	}
	return httpapi.Data(registrationAvailability{Open: available}), nil
}
