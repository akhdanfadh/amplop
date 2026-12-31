package identityapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/infra/httpapi"
)

// currentSession is the signed-in account, whether it is an administrator
// without two-factor authentication, whether its email is verified, and
// whether amplop is under maintenance.
type currentSession struct {
	Email         string       `json:"email"`
	Role          account.Role `json:"role" enum:"member,admin"`
	TOTPRequired  bool         `json:"totpRequired" doc:"Whether this is an administrator whose two-factor authentication is not on. The server refuses nothing for it."`
	EmailVerified bool         `json:"emailVerified" doc:"Whether the account proved control of its email address with a verification link."`
	// UnderMaintenance comes with the session, so a client has it before it
	// draws a signed-in page.
	UnderMaintenance bool `json:"underMaintenance" doc:"Whether amplop is under maintenance: only administrators can then use it."`
}

// registerGetCurrentSession adds the signed-in account operation.
func registerGetCurrentSession(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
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
	return httpapi.Data(currentSession{
		Email: identity.User.Email, Role: identity.User.Role,
		TOTPRequired: identity.TOTPRequired, EmailVerified: identity.EmailVerified,
		UnderMaintenance: identity.UnderMaintenance,
	}), nil
}

// signOutOutput clears the browser cookie without a response body.
type signOutOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

// registerDeleteCurrentSession adds browser session deletion.
func registerDeleteCurrentSession(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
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
