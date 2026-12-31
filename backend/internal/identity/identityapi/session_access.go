package identityapi

import (
	"context"
	"errors"
	"net/http"

	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/access"
	"amplop/internal/util/sensitive"
)

const sessionOnHoldType = httpapi.ProblemPrefix + "session-on-hold"

// sessionChecker is identity's [httpapi.Checker]: whether a session cookie's
// secret names a live session, and whether it may call an operation.
type sessionChecker struct {
	service *session.Service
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
// It refuses with the unauthenticated problem when no session is left, and
// with [keptOutProblem] or [forbiddenProblem], beside the caller, when it may
// not.
func (c sessionChecker) Check(ctx context.Context, secret sensitive.Text, level access.Level) (httpapi.Caller, context.Context, error) {
	current, err := c.service.Current(ctx, secret)
	if errors.Is(err, session.ErrUnauthenticated) {
		return httpapi.Caller{}, ctx, httpapi.Unauthenticated()
	}
	if err != nil {
		return httpapi.Caller{}, ctx, err
	}

	identity := current.Identity
	caller := httpapi.Caller{
		MemberID:  identity.User.ID,
		SessionID: current.Session.ID(),
	}
	// Before the level: what maintenance keeps out is told why, not that it
	// lacks access.
	if identity.KeptOut && level > access.Session {
		return caller, ctx, keptOutProblem()
	}
	if identity.Access < level {
		return caller, ctx, forbiddenProblem()
	}
	return caller, context.WithValue(ctx, currentKey{}, current), nil
}

// addAccessRefusals documents the refusals of [sessionChecker] on the
// operations whose level can meet them.
//
// DESIGN: only an administrator operation can answer forbidden: every
// session reaches a member's level, but one that maintenance keeps out, which
// is answered before.
func addAccessRefusals(api *httpapi.API) {
	api.AddRefusal(keptOutProblem(), []access.Level{access.Member, access.Admin},
		"Maintenance keeps the account out. The request was not handled: send it again once Get Maintenance says that maintenance has ended.", "Signed-in operations but Get Current Session, Sign Out, and those tagged Redirects")
	api.AddRefusal(forbiddenProblem(), []access.Level{access.Admin},
		"The account is not an administrator.", "Administrator operations")
}

// keptOutProblem is the response to a member's session while amplop is under
// maintenance: the request was not handled, and the session stays. It has a
// type of its own, apart from a form's refusal for maintenance, since a client
// waits on this one and shows the other.
func keptOutProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusForbidden, sessionOnHoldType, "Session on hold",
		"Only administrators can use amplop during maintenance. Try again afterwards.")
}

// forbiddenProblem is the response for an account without the required access.
func forbiddenProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusForbidden, httpapi.ProblemPrefix+"forbidden",
		"Access denied", "You do not have access to this operation.")
}
