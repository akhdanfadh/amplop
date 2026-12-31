package identityapi

import (
	"context"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
)

const (
	maintenancePath      = "/maintenance"
	underMaintenanceType = httpapi.ProblemPrefix + "under-maintenance"
)

type maintenanceHandler struct {
	sessions *session.Service
	service  *maintenance.Service
}

func registerMaintenance(api *httpapi.API, sessions *session.Service, service *maintenance.Service) {
	handler := maintenanceHandler{sessions: sessions, service: service}

	registerGetMaintenance(api, handler)
	registerSaveMaintenance(api, handler)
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
			"A value that amplop is at already changes and records nothing, so a start leaves a restore's maintenance as it is. Each start and each end is recorded in the audit log.",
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
	return nil, h.service.End(ctx, actorID)
}

func saveMaintenanceResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	responses[strconv.Itoa(http.StatusUnprocessableEntity)].Description = "The request inputs or the password are invalid."
	passwordProofResponses(responses)
	return responses
}
