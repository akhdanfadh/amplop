package identityapi

import (
	"context"
	"errors"
	"net/http"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
)

// sessionChecker is identity's [httpapi.Checker]: whether a session cookie's
// secret names a live session, and whether it may call an operation.
type sessionChecker struct {
	service sessionService
}

// currentKey identifies the checked session and identity in the request
// context.
type currentKey struct{}

// currentFrom returns the checked session and identity [sessionChecker]
// stored in ctx. It panics when ctx has none: the operation is public, or
// ctx is not a request's.
func currentFrom(ctx context.Context) session.Authenticated {
	return ctx.Value(currentKey{}).(session.Authenticated)
}

// Check returns the caller secret's session identifies, and ctx carrying
// the session for [currentFrom], when it may call an operation of level.
// It refuses with the unauthenticated problem when no session is left,
// and with [totpRequiredProblem] or [forbiddenProblem] when it may not.
func (c sessionChecker) Check(ctx context.Context, secret string, level access.Level) (httpapi.Caller, context.Context, error) {
	current, err := c.service.Current(ctx, secret)
	if errors.Is(err, session.ErrUnauthenticated) {
		return httpapi.Caller{}, ctx, httpapi.Unauthenticated()
	}
	if err != nil {
		return httpapi.Caller{}, ctx, err
	}

	identity := current.Identity
	known := identity.Access >= access.Enrollment && identity.Access <= access.Admin && knownRole(identity)
	// An administrator without two-factor authentication may only set it up.
	if known && level > access.Enrollment && identity.User.Role == account.RoleAdmin && identity.TOTPRequired {
		return httpapi.Caller{}, ctx, totpRequiredProblem()
	}
	if !known || identity.Access < level || (level == access.Admin && identity.User.Role != account.RoleAdmin) {
		return httpapi.Caller{}, ctx, forbiddenProblem()
	}
	caller := httpapi.Caller{
		MemberID:  memberid.From(identity.User.ID),
		SessionID: current.Session.ID(),
	}
	return caller, context.WithValue(ctx, currentKey{}, current), nil
}

// knownRole reports whether identity's role is one access checks know.
func knownRole(identity session.Identity) bool {
	return identity.User.Role == account.RoleMember || identity.User.Role == account.RoleAdmin
}

// addAccessRefusals documents the refusals of [sessionChecker] on the
// operations whose level can meet them.
//
// DESIGN: only an administrator operation can answer forbidden, because no
// session the check gets reaches its other forbidden refusals: an
// administrator without two-factor authentication has enrollment access and
// is refused with totp-required first, and a session of an unknown role
// fails the session check before access is compared.
func addAccessRefusals(api *httpapi.API) {
	api.AddRefusal(forbiddenProblem(), []access.Level{access.Admin},
		"The account is not an administrator.", "Administrator operations")
	api.AddRefusal(totpRequiredProblem(), []access.Level{access.Member, access.Admin},
		"The administrator has not set up two-factor authentication.", "Operations beyond two-factor setup")
}

// totpRequiredProblem is the response for an administrator without
// confirmed TOTP, whose session may only set it up.
func totpRequiredProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusForbidden, httpapi.ProblemPrefix+"totp-required",
		"TOTP required", "Set up two-factor authentication to continue.")
}

// forbiddenProblem is the response for an account without the required access.
func forbiddenProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusForbidden, httpapi.ProblemPrefix+"forbidden",
		"Access denied", "You do not have access to this operation.")
}
