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
// with [forbiddenProblem], beside the caller, when it may not.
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
	if identity.Access < level {
		return caller, ctx, forbiddenProblem()
	}
	return caller, context.WithValue(ctx, currentKey{}, current), nil
}

// addAccessRefusals documents the refusals of [sessionChecker] on the
// operations whose level can meet them.
//
// DESIGN: only an administrator operation can answer forbidden: every
// session reaches a member's level.
func addAccessRefusals(api *httpapi.API) {
	api.AddRefusal(forbiddenProblem(), []access.Level{access.Admin},
		"The account is not an administrator.", "Administrator operations")
}

// forbiddenProblem is the response for an account without the required access.
func forbiddenProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusForbidden, httpapi.ProblemPrefix+"forbidden",
		"Access denied", "You do not have access to this operation.")
}
