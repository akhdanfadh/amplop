package identityapi

import (
	"context"
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/maintenance"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/memberid"
)

// currentSession is the signed-in account, whether its email is verified,
// whether and why amplop is under maintenance, whether that keeps the account
// out, and the notice of the last restore.
type currentSession struct {
	Email         string       `json:"email"`
	Role          account.Role `json:"role" enum:"member,admin"`
	EmailVerified bool         `json:"emailVerified" doc:"Whether the account proved control of its email address with a verification link."`
	// UnderMaintenance comes with the session, so a client has it before it
	// draws a signed-in page.
	UnderMaintenance  bool                `json:"underMaintenance" doc:"Whether amplop is under maintenance: only administrators can then use it."`
	MaintenanceReason *maintenance.Reason `json:"maintenanceReason" nullable:"true" enum:"by-hand,restore" doc:"Why amplop is under maintenance; null while it is not. restore is a maintenance that a recorded restore started, until its first end."`
	KeptOut           bool                `json:"keptOut" doc:"Whether maintenance keeps this account out: the session stays, and until maintenance ends it can only call Get Current Session and Sign Out."`
	// Here and not in an operation of its own, so a page knows of it before it
	// first draws, with no request more.
	RestoreNotice *restoreNotice `json:"restoreNotice,omitempty" doc:"Present after amplop's database was restored from a backup. Absent for an account made since."`
}

// restoreNotice is what an account is told of the last restore.
type restoreNotice struct {
	RestoredAt  time.Time  `json:"restoredAt" doc:"When the restore was recorded."`
	DataAsOf    *time.Time `json:"dataAsOf" nullable:"true" doc:"The time the restored data is from, read from the newest run of background work: shortly before the backup, or up to about an hour before it when Gmail cannot be connected. It is later than the backup if amplop ran on the restored data before the restore was recorded. Null when it is not known."`
	DismissedAt *time.Time `json:"dismissedAt" nullable:"true" doc:"When the account dismissed the notice (Dismiss Restore Notice). Null until then: a client shows it on every page once maintenanceReason is no longer restore."`
}

// registerGetCurrentSession adds the signed-in account operation.
func registerGetCurrentSession(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Session(), huma.Operation{
		OperationID: "getCurrentSession",
		Method:      http.MethodGet,
		Path:        currentSessionPath,
		Summary:     "Get Current Session",
		Tags:        []string{tagSessions},
		Description: "Returns the signed-in account and, if the account was made before the last restore, the notice of that restore.",
	}, handler.handleGetCurrentSession)
}

// handleGetCurrentSession returns the identity checked by access middleware,
// and the account's notice of a restore.
func (h sessionHandler) handleGetCurrentSession(ctx context.Context, _ *struct{}) (*httpapi.Output[currentSession], error) {
	identity := currentFrom(ctx).Identity
	restore, err := h.readRestoreNotice(ctx, identity.User.ID)
	if err != nil {
		return nil, err
	}
	var reason *maintenance.Reason
	if identity.Maintenance.Active {
		reason = &identity.Maintenance.Reason
	}
	return httpapi.Data(currentSession{
		Email: identity.User.Email, Role: identity.User.Role, EmailVerified: identity.EmailVerified,
		UnderMaintenance: identity.Maintenance.Active, MaintenanceReason: reason,
		KeptOut: identity.KeptOut, RestoreNotice: restore,
	}), nil
}

// readRestoreNotice returns the notice of the last restore of the user with
// userID, nil for none.
func (h sessionHandler) readRestoreNotice(ctx context.Context, userID memberid.ID) (*restoreNotice, error) {
	current, err := h.restoreNotices.Current(ctx, userID)
	if err != nil || current == nil {
		return nil, err
	}
	return &restoreNotice{RestoredAt: current.RestoredAt, DataAsOf: current.DataAsOf, DismissedAt: current.DismissedAt}, nil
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
