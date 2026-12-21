package identityapi

import (
	"context"
	"net/http"
	"net/netip"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/registration"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/memberid"
)

const (
	registrationPath         = "/registration"
	registrationSettingsPath = registrationPath + "/settings"
	registrationLinksPath    = registrationPath + "/links"
	registrationRedeemPath   = registrationLinksPath + "/redeem"
)

type registrationService interface {
	Settings(ctx context.Context) (registration.Settings, error)
	Save(ctx context.Context, actorID memberid.ID, state registration.State) (registration.Settings, error)
}

type registrationRequestService interface {
	Send(ctx context.Context, email string, client netip.Addr) error
}

type registrationCompletionService interface {
	Complete(ctx context.Context, input registration.CompleteInput) (account.User, error)
}

type registrationHandler struct {
	service    registrationService
	requests   registrationRequestService
	completion registrationCompletionService
}

func registerRegistration(api *httpapi.API, service registrationService, requests registrationRequestService, completion registrationCompletionService) {
	handler := registrationHandler{service: service, requests: requests, completion: completion}

	registerGetRegistration(api, handler)
	registerRegistrationSettings(api, handler)
	registerRegistrationSave(api, handler)
	registerRegistrationRequest(api, handler)
	registerRegistrationComplete(api, handler)
}

type registrationAvailability struct {
	Open bool `json:"open" doc:"Whether visitors can ask for a registration link now: an administrator opened registration and the system email settings in use passed a test."`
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
	settings, err := h.service.Settings(ctx)
	if err != nil {
		return nil, err
	}
	// Paused reads as closed here: visitors cannot ask for a link, though a
	// link already delivered still works.
	return httpapi.Data(registrationAvailability{Open: settings.Status == registration.StatusOpen}), nil
}
