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
	UnderMaintenance bool               `json:"underMaintenance" enum:"false" doc:"Always false, which ends maintenance: only a restore starts it."`
	CurrentPassword  httpapi.SecretText `json:"currentPassword,omitempty" writeOnly:"true" maxLength:"128" doc:"The account's current password. Needed to end maintenance after a restore. Every end checks a given one, and a wrong one counts toward the sign-in limits."`
}

func registerSaveMaintenance(api *httpapi.API, handler maintenanceHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID:   "saveMaintenance",
		Method:        http.MethodPut,
		Path:          maintenancePath,
		Summary:       "Save Maintenance",
		Tags:          []string{tagMaintenance},
		Description:   "Ends maintenance. When amplop is not under maintenance, it changes and records nothing. An end is recorded in the audit log.",
		DefaultStatus: http.StatusNoContent,
		Responses:     saveMaintenanceResponses(api),
	}, handler.handleSaveMaintenance)
}

func (h maintenanceHandler) handleSaveMaintenance(ctx context.Context, in *passwordProofInput[newMaintenanceState]) (*struct{}, error) {
	// The actor is the checked session's account, never a request value.
	actorID := currentFrom(ctx).Identity.User.ID
	// 1. Check a given password before the end takes its lock: the hash is
	// slow.
	var proven bool
	if password := in.Body.CurrentPassword.Text; !password.IsZero() {
		if err := verifyPasswordProof(ctx, h.sessions, password, in.addr); err != nil {
			return nil, err
		}
		proven = true
	}
	// 2. End under the lock, which reads whether amplop is under maintenance
	// now, and so whether this end needed the password.
	return nil, passwordProblem(h.service.End(ctx, actorID, proven))
}

func saveMaintenanceResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	responses[strconv.Itoa(http.StatusUnprocessableEntity)].Description = "The request inputs or the password are invalid."
	passwordProofResponses(responses)
	return responses
}
