package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
)

const (
	maintenancePath         = "/maintenance"
	maintenanceSettingsPath = maintenancePath + "/settings"
	underMaintenanceType    = httpapi.ProblemPrefix + "under-maintenance"
	noPasswordChoiceType    = httpapi.ProblemPrefix + "no-password-choice"
)

type maintenanceHandler struct {
	sessions *session.Service
	service  *maintenance.Service
}

func registerMaintenance(api *httpapi.API, sessions *session.Service, service *maintenance.Service) {
	handler := maintenanceHandler{sessions: sessions, service: service}

	registerGetMaintenance(api, handler)
	registerSaveMaintenance(api, handler)
	registerGetMaintenanceSettings(api, handler)
	registerSaveMaintenanceSettings(api, handler)
}

// underMaintenanceProblem returns the answer with detail to what is refused
// while amplop is under maintenance.
func underMaintenanceProblem(detail string) *httpapi.Problem {
	return httpapi.NewProblem(http.StatusForbidden, underMaintenanceType, "Under maintenance", detail)
}

type maintenanceState struct {
	UnderMaintenance bool `json:"underMaintenance" doc:"Whether amplop is under maintenance: only administrators can then use it, and nobody can register or ask for a password reset."`
}

func registerGetMaintenance(api *httpapi.API, handler maintenanceHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "getMaintenance",
		Method:      http.MethodGet,
		Path:        maintenancePath,
		Summary:     "Get Maintenance",
		Tags:        []string{tagMaintenance},
		Description: "Whether amplop is under maintenance.",
	}, handler.handleGetMaintenance)
}

func (h maintenanceHandler) handleGetMaintenance(ctx context.Context, _ *struct{}) (*httpapi.Output[maintenanceState], error) {
	active, err := h.service.Active(ctx)
	if err != nil {
		return nil, err
	}
	return httpapi.Data(maintenanceState{UnderMaintenance: active}), nil
}

// newMaintenanceState is the save request body.
type newMaintenanceState struct {
	UnderMaintenance bool `json:"underMaintenance" doc:"True starts maintenance, false ends it."`
	PasswordProof
}

func registerSaveMaintenance(api *httpapi.API, handler maintenanceHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "saveMaintenance",
		Method:      http.MethodPut,
		Path:        maintenancePath,
		Summary:     "Save Maintenance",
		Tags:        []string{tagMaintenance},
		Description: "Starts or ends maintenance. During it only administrators can use amplop, and background work goes on; a member's session stays, and works again once maintenance ends. " +
			"Each request checks the account's password, also one that changes nothing, and wrong passwords count toward the sign-in limits. " +
			"A value that amplop is at already changes and records nothing, so a start leaves a restore's maintenance as it is. " +
			"The end of a restore's maintenance also expires every member's password, unless keepPasswords is saved as true, and then emails each active account that was not emailed about the restore yet, if system email has passed a test. " +
			"Each start and each end is recorded in the audit log, and so is that passwords expired.",
		DefaultStatus: http.StatusNoContent,
		Responses:     saveMaintenanceResponses(api),
	}, handler.handleSaveMaintenance)
}

func (h maintenanceHandler) handleSaveMaintenance(ctx context.Context, in *passwordProofInput[newMaintenanceState]) (*struct{}, error) {
	// The actor is the checked session's account, never a request value.
	actorID := currentFrom(ctx).Identity.User.ID
	// Before either, so the request alone says that the password is read, and
	// the slow hash runs under no lock.
	if err := verifyPasswordProof(ctx, h.sessions, in.Body.CurrentPassword.Text, in.addr); err != nil {
		return nil, err
	}
	if in.Body.UnderMaintenance {
		return nil, h.service.Start(ctx, actorID)
	}
	return nil, saveMaintenanceProblem(h.service.End(ctx, actorID))
}

func saveMaintenanceResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	responses[strconv.Itoa(http.StatusUnprocessableEntity)].Description = "The request inputs or the password are invalid."
	passwordProofResponses(responses)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "An active member's password would expire, and system email has passed no test message since the restore."
	conflict.Content[httpapi.ProblemContentType].Example = saveMaintenanceProblem(maintenance.ErrSystemEmailNotTested)
	return responses
}

// saveMaintenanceProblem maps the failure of an end of maintenance that needs a
// test message, or returns err unchanged.
func saveMaintenanceProblem(err error) error {
	if errors.Is(err, maintenance.ErrSystemEmailNotTested) {
		return httpapi.NewProblem(http.StatusConflict, systemEmailNotTestedType, "System email not tested",
			"Send a test message that passes before ending maintenance. Or choose to keep the old passwords, but only if the backup has everyone's newest one.")
	}
	return err
}

// maintenanceSettings is what can be done to maintenance now, and the choice
// its end carries out.
type maintenanceSettings struct {
	KeepPasswords bool `json:"keepPasswords" doc:"Whether the end of a restore's maintenance leaves members' passwords as they were when the backup was made. False, the value after a restore, expires them."`
	// Listed here, so every client offers only what the service accepts
	// instead of restating its rule (AGENTS.md, "API contract").
	AllowedActions                []maintenance.Action `json:"allowedActions" nullable:"false" doc:"What an administrator can ask now: start (Save Maintenance with underMaintenance true), end (with false), and choose-passwords (Save Maintenance Settings). choose-passwords is there only during a restore's maintenance while amplop has members, and end is missing there while passwords are not kept, an active member exists, and no test message has passed since the restore. An action that would change nothing is not listed. A listed action can still be refused when something changed since this read. Clients ignore values they don't know."`
	SystemEmailTestedSinceRestore bool                 `json:"systemEmailTestedSinceRestore" doc:"Whether system email has passed a test message since the last restore, which explains a missing end. False when amplop was never restored."`
}

// TransformSchema lists allowedActions' values from [maintenance.Actions].
func (maintenanceSettings) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	actions := maintenance.Actions()
	values := make([]any, 0, len(actions))
	for _, action := range actions {
		values = append(values, string(action))
	}
	s.Properties["allowedActions"].Items.Enum = values
	return s
}

// maintenanceSettingsOf returns settings in the response's shape.
func maintenanceSettingsOf(settings maintenance.Settings) maintenanceSettings {
	return maintenanceSettings{
		KeepPasswords: settings.KeepPasswords,
		// Empty, not nil: the contract promises a list, never null.
		AllowedActions:                append([]maintenance.Action{}, settings.AllowedActions...),
		SystemEmailTestedSinceRestore: settings.SystemEmailTestedSinceRestore,
	}
}

func registerGetMaintenanceSettings(api *httpapi.API, handler maintenanceHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "getMaintenanceSettings",
		Method:      http.MethodGet,
		Path:        maintenanceSettingsPath,
		Summary:     "Get Maintenance Settings",
		Tags:        []string{tagMaintenance},
		Description: "What can be done to maintenance now, and the choice its end carries out.",
	}, handler.handleGetMaintenanceSettings)
}

func (h maintenanceHandler) handleGetMaintenanceSettings(ctx context.Context, _ *struct{}) (*httpapi.Output[maintenanceSettings], error) {
	settings, err := h.service.Settings(ctx)
	if err != nil {
		return nil, err
	}
	return httpapi.Data(maintenanceSettingsOf(settings)), nil
}

// newMaintenanceSettings is the save request body.
type newMaintenanceSettings struct {
	KeepPasswords bool `json:"keepPasswords" doc:"True leaves members' passwords as they were when the backup was made; false expires them when maintenance ends."`
}

func registerSaveMaintenanceSettings(api *httpapi.API, handler maintenanceHandler) {
	// No repeat mark: one a client sent by itself after a lost answer could
	// bring a choice back after someone took it back.
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "saveMaintenanceSettings",
		Method:      http.MethodPut,
		Path:        maintenanceSettingsPath,
		Summary:     "Save Maintenance Settings",
		Tags:        []string{tagMaintenance},
		Description: "Chooses, during the maintenance a restore started, whether its end leaves members' passwords as they are. The choice can be changed until maintenance ends. A value that is saved already changes and records nothing, and a change is recorded in the audit log.",
		Responses:   saveMaintenanceSettingsResponses(api),
	}, handler.handleSaveMaintenanceSettings)
}

func (h maintenanceHandler) handleSaveMaintenanceSettings(ctx context.Context, in *struct{ Body newMaintenanceSettings }) (*httpapi.Output[maintenanceSettings], error) {
	// The actor is the checked session's account, never a request value.
	saved, err := h.service.SaveSettings(ctx, currentFrom(ctx).Identity.User.ID, in.Body.KeepPasswords)
	if err != nil {
		return nil, saveMaintenanceSettingsProblem(err)
	}
	return httpapi.Data(maintenanceSettingsOf(saved)), nil
}

func saveMaintenanceSettingsResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No restore's maintenance is on, or amplop has no member."
	conflict.Content[httpapi.ProblemContentType].Example = saveMaintenanceSettingsProblem(maintenance.ErrNoPasswordChoice)
	return responses
}

func saveMaintenanceSettingsProblem(err error) error {
	if errors.Is(err, maintenance.ErrNoPasswordChoice) {
		return httpapi.NewProblem(http.StatusConflict, noPasswordChoiceType, "No choice about passwords",
			"What happens to passwords can be chosen only during maintenance after a restore, while amplop has members.")
	}
	return err
}
