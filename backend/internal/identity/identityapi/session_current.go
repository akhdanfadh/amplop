package identityapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/maintenance"
	"amplop/internal/infra/httpapi"
)

// currentSession is the signed-in account, whether its email is verified,
// whether and why amplop is under maintenance, and whether that keeps the
// account out.
type currentSession struct {
	Email         string       `json:"email"`
	Role          account.Role `json:"role" enum:"member,admin"`
	EmailVerified bool         `json:"emailVerified" doc:"Whether the account proved control of its email address with a verification link."`
	// UnderMaintenance comes with the session, so a client has it before it
	// draws a signed-in page.
	UnderMaintenance  bool                `json:"underMaintenance" doc:"Whether amplop is under maintenance: only administrators can then use it."`
	MaintenanceReason *maintenance.Reason `json:"maintenanceReason" nullable:"true" enum:"by-hand,restore" doc:"Why amplop is under maintenance; null while it is not. restore is a maintenance that a recorded restore started, until its first end."`
	KeptOut           bool                `json:"keptOut" doc:"Whether maintenance keeps this account out: the session stays, and until maintenance ends it can only call Get Current Session and Sign Out."`
}

// registerGetCurrentSession adds the signed-in account operation.
func registerGetCurrentSession(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Session(), huma.Operation{
		OperationID: "getCurrentSession",
		Method:      http.MethodGet,
		Path:        currentSessionPath,
		Summary:     "Get Current Session",
		Tags:        []string{tagSessions},
		Description: "Returns the signed-in account.",
	}, handler.handleGetCurrentSession)
}

// handleGetCurrentSession returns the identity checked by access middleware.
func (h sessionHandler) handleGetCurrentSession(ctx context.Context, _ *struct{}) (*httpapi.Output[currentSession], error) {
	identity := currentFrom(ctx).Identity
	var reason *maintenance.Reason
	if identity.Maintenance.Active {
		reason = &identity.Maintenance.Reason
	}
	return httpapi.Data(currentSession{
		Email: identity.User.Email, Role: identity.User.Role, EmailVerified: identity.EmailVerified,
		UnderMaintenance: identity.Maintenance.Active, MaintenanceReason: reason,
		KeptOut: identity.KeptOut,
	}), nil
}

// signOutOutput clears the browser cookie without a response body.
type signOutOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

// registerDeleteCurrentSession adds browser session deletion.
func registerDeleteCurrentSession(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Session(), huma.Operation{
		OperationID:   "deleteCurrentSession",
		Method:        http.MethodDelete,
		Path:          currentSessionPath,
		Summary:       "Sign Out",
		Tags:          []string{tagSessions},
		Description:   "Ends the current session.",
		DefaultStatus: http.StatusNoContent,
	}, handler.handleDeleteCurrentSession)
}

// handleDeleteCurrentSession deletes the checked session and clears its cookie.
func (h sessionHandler) handleDeleteCurrentSession(ctx context.Context, _ *struct{}) (*signOutOutput, error) {
	current := currentFrom(ctx)
	if err := h.service.SignOut(ctx, current.Session); err != nil {
		return nil, err
	}
	return &signOutOutput{SetCookie: httpapi.ClearedSessionCookie()}, nil
}
