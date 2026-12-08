package httpapi

import (
	"context"
	"errors"
	"net/http"
	"uuid"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"

	"amplop/internal/util/access"
	"amplop/internal/util/memberid"
)

// accessKey names the shared operation metadata entry for required access.
const accessKey = "access"

// Caller is who sent a request to an operation that needs a session.
type Caller struct {
	MemberID  memberid.ID
	SessionID uuid.UUID
}

// callerKey identifies the [Caller] in a request's context.
type callerKey struct{}

// CallerFrom returns the caller the access check stored in ctx. It panics
// when ctx has none: the operation is public, or ctx is not a request's.
func CallerFrom(ctx context.Context) Caller {
	return ctx.Value(callerKey{}).(Caller)
}

// Checker decides who may call an operation.
type Checker interface {
	// Check returns the caller that secret, a session cookie's value,
	// identifies, if they may call an operation of level, and the context
	// that operation's handler runs with: ctx, or one that carries what the
	// checker's own handlers read. To refuse, it returns a *problem: the
	// unauthenticated one when no session is left, or one added with
	// [API.AddRefusal]. Any other error is a failed check.
	Check(ctx context.Context, secret string, level access.Level) (Caller, context.Context, error)
}

// withAccess enforces each operation's access level before parsing its inputs.
// Missing or invalid access metadata requires admin access.
func withAccess(api huma.API, checker Checker) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		op := ctx.Operation()
		if !needsSession(op) {
			next(ctx)
			return
		}

		// Keep account-specific responses out of browser and proxy HTTP caches.
		ctx.SetHeader("Cache-Control", "no-store")
		cookie, err := huma.ReadCookie(ctx, sessionCookieName)
		if err != nil || cookie.Value == "" {
			refuse(ctx, unauthenticatedProblem())
			return
		}
		caller, checked, err := checker.Check(ctx.Context(), cookie.Value, operationAccess(op))
		if refusal, ok := errors.AsType[*problem](err); ok {
			refuse(ctx, refusal)
			return
		}
		if err != nil {
			huma.WriteErr(api, ctx, http.StatusInternalServerError, "Session check failed.", err) //nolint:errcheck // WriteErr prints a failed write to stderr itself.
			return
		}
		next(huma.WithContext(ctx, context.WithValue(checked, callerKey{}, caller)))
	}
}

// refuse answers refusal, a problem of the access check. The
// unauthenticated one also clears the session cookie.
func refuse(ctx huma.Context, refusal *problem) {
	if refusal.Type == unauthenticatedType {
		cleared := sessionCookie("", -1)
		ctx.AppendHeader("Set-Cookie", cleared.String())
	}
	writeProblem(humagin.Unwrap(ctx), refusal)
}

// Lookup returns who secret, a session cookie's value, identifies, for an
// operation that answers a refused session itself. found is false when no
// session is left or it may not call a member's operation.
func (a *API) Lookup(ctx context.Context, secret string) (caller Caller, found bool, err error) {
	if secret == "" {
		return Caller{}, false, nil
	}
	caller, _, err = a.checker.Check(ctx, secret, access.Member)
	if _, refused := errors.AsType[*problem](err); refused {
		return Caller{}, false, nil
	}
	if err != nil {
		return Caller{}, false, err
	}
	return caller, true, nil
}

// operationAccess returns op's required access level from its metadata.
// Missing or invalid metadata requires admin access.
func operationAccess(op *huma.Operation) access.Level {
	level, ok := op.Metadata[accessKey].(access.Level)
	if !ok || level < access.Public || level > access.Admin {
		return access.Admin
	}
	return level
}

// needsSession reports whether [withAccess] refuses a request to op without
// a session.
func needsSession(op *huma.Operation) bool {
	return operationAccess(op) > access.Public
}

const unauthenticatedType = problemPrefix + "unauthenticated"

// unauthenticatedDescription is the unauthenticated row's summary in
// [sharedProblems], which describes every operation's 401.
const unauthenticatedDescription = "No valid session identifies a current account. The session cookie is cleared."

// unauthenticatedProblem is the safe response for a missing or invalid
// session.
//
// DESIGN: every response with it clears the session cookie. [withAccess] sets
// the header itself, and [normalizeError] sets it on a handler's response, so
// a new handler gets it without asking. The alternative, a helper each
// handler returns instead, makes a handler that forgets it leave a dead
// cookie behind.
func unauthenticatedProblem() *problem {
	return newProblem(http.StatusUnauthorized, unauthenticatedType, "Sign-in required", "Sign in to continue.")
}
