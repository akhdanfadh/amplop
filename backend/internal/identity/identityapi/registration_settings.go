package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/registration"
	"amplop/internal/infra/httpapi"
)

type registrationSettings struct {
	Status            registration.Status `json:"status" enum:"closed,open,paused" doc:"Closed: visitors cannot register. Open: anyone who can reach this amplop can register. Paused: opened, but the system email settings in use have not passed a test, so visitors cannot ask for a link until one does, though a link already delivered still works. Under maintenance nobody can register, whatever the status."`
	SystemEmailTested bool                `json:"systemEmailTested" doc:"Whether the system email settings in use passed a test, which opening registration needs."`
	// Listed here, so every client offers only what the service accepts
	// instead of restating its rule (AGENTS.md, "API contract").
	AllowedActions []registration.Action `json:"allowedActions" nullable:"false" doc:"What an administrator can ask of registration now: open (Save Registration Settings with open true) and close (with open false). open is missing until the system email settings in use pass a test. An action that would change nothing succeeds without a change: closing registration already closed, which is listed, and opening registration already opened, which is not listed while it is paused. A listed action can still be refused when the settings changed since this read. Clients ignore values they don't know."`
}

// TransformSchema lists allowedActions' values from [registration.Actions].
func (registrationSettings) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	actions := registration.Actions()
	values := make([]any, 0, len(actions))
	for _, action := range actions {
		values = append(values, string(action))
	}
	s.Properties["allowedActions"].Items.Enum = values
	return s
}

func registerGetRegistrationSettings(api *httpapi.API, handler registrationHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "getRegistrationSettings",
		Method:      http.MethodGet,
		Path:        registrationSettingsPath,
		Summary:     "Get Registration Settings",
		Tags:        []string{tagRegistration},
	}, handler.handleGetRegistrationSettings)
}

func (h registrationHandler) handleGetRegistrationSettings(ctx context.Context, _ *struct{}) (*httpapi.Output[registrationSettings], error) {
	settings, err := h.service.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return httpapi.Data(registrationSettingsOf(settings)), nil
}

// registrationSettingsOf returns settings in the response's shape.
func registrationSettingsOf(settings registration.Settings) registrationSettings {
	// Empty, not nil: the contract promises a list, never null.
	actions := append([]registration.Action{}, settings.AllowedActions...)
	return registrationSettings{
		Status:            settings.Status,
		SystemEmailTested: settings.SystemEmailTested,
		AllowedActions:    actions,
	}
}

const systemEmailNotTestedType = httpapi.ProblemPrefix + "system-email-not-tested"

// newRegistrationSettings is the save request body.
type newRegistrationSettings struct {
	Open bool `json:"open" doc:"True opens registration to anyone who can reach this amplop; false closes it."`
}

func registerSaveRegistrationSettings(api *httpapi.API, handler registrationHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "saveRegistrationSettings",
		Method:      http.MethodPut,
		Path:        registrationSettingsPath,
		Summary:     "Save Registration Settings",
		Tags:        []string{tagRegistration},
		Description: "Opens or closes registration. Opening needs system email settings that passed a test; closing always succeeds. A save that changes the state is recorded in the audit log.",
		Responses:   saveRegistrationSettingsResponses(api),
	}, handler.handleSaveRegistrationSettings)
}

func (h registrationHandler) handleSaveRegistrationSettings(ctx context.Context, in *struct{ Body newRegistrationSettings }) (*httpapi.Output[registrationSettings], error) {
	save := h.service.Close
	if in.Body.Open {
		save = h.service.Open
	}
	// The actor is the checked session's account, never a request value.
	saved, err := save(ctx, currentFrom(ctx).Identity.User.ID)
	if err != nil {
		return nil, saveRegistrationSettingsProblem(err)
	}
	return httpapi.Data(registrationSettingsOf(saved)), nil
}

func saveRegistrationSettingsResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The system email settings in use have not passed a test."
	conflict.Content[httpapi.ProblemContentType].Example = saveRegistrationSettingsProblem(registration.ErrSystemEmailNotTested)
	return responses
}

func saveRegistrationSettingsProblem(err error) error {
	if errors.Is(err, registration.ErrSystemEmailNotTested) {
		return httpapi.NewProblem(http.StatusConflict, systemEmailNotTestedType, "System email not tested",
			"Save the system email settings and send a test message that passes before opening registration.")
	}
	return err
}
