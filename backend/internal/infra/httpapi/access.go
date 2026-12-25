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
	"amplop/internal/util/sensitive"
)

// accessKey names the operation metadata entry its group's level stamp sits in.
const accessKey = "access"

// Caller is who sent a request to an operation that needs a session.
type Caller struct {
	MemberID  memberid.ID
	SessionID uuid.UUID
}

// callerKey identifies the [Caller] in the context a handler gets, and in
// the request's Gin context, where [withRequestLog] reads it.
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
	// checker's own handlers read. To refuse, it returns a *Problem: the
	// unauthenticated one when no session is left, or one added with
	// [API.AddRefusal], beside the caller it refuses, whom the request's log
	// line names. Any other error is a failed check.
	Check(ctx context.Context, secret sensitive.Text, level access.Level) (Caller, context.Context, error)
}

// withAccess enforces level, the access level of its group's operations,
// before parsing their inputs.
func withAccess(api huma.API, checker Checker, level access.Level) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		if level == access.Public {
			next(ctx)
			return
		}

		secret := SessionSecret(ctx)
		if secret.IsZero() {
			refuse(ctx, Unauthenticated())
			return
		}
		caller, checked, err := checker.Check(ctx.Context(), secret, level)
		// The request's log line reads the caller from the Gin context, also
		// one refused here: the handler's own context ends with the handler.
		if caller != (Caller{}) {
			humagin.Unwrap(ctx).Set(callerKey{}, caller)
		}
		if refusal, ok := errors.AsType[*Problem](err); ok {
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
func refuse(ctx huma.Context, refusal *Problem) {
	if refusal.Type == unauthenticatedType {
		cleared := ClearedSessionCookie()
		ctx.AppendHeader("Set-Cookie", cleared.String())
	}
	writeProblem(humagin.Unwrap(ctx), refusal)
}

// Lookup returns who secret, a session cookie's value, identifies, for an
// operation that answers a refused session itself. found is false when no
// session is left or it may not call a member's operation.
func (a *API) Lookup(ctx context.Context, secret sensitive.Text) (caller Caller, found bool, err error) {
	if secret.IsZero() {
		return Caller{}, false, nil
	}
	caller, _, err = a.checker.Check(ctx, secret, access.Member)
	if _, refused := errors.AsType[*Problem](err); refused {
		return Caller{}, false, nil
	}
	if err != nil {
		return Caller{}, false, err
	}
	return caller, true, nil
}

// operationAccess returns the access level op's group gave it, or zero for
// an operation outside every group.
func operationAccess(op *huma.Operation) access.Level {
	stamp, _ := op.Metadata[accessKey].(levelStamp)
	return stamp.level
}

// needsSession reports whether [withAccess] refuses a request to op without
// a session.
func needsSession(op *huma.Operation) bool {
	return operationAccess(op) > access.Public
}

const unauthenticatedType = ProblemPrefix + "unauthenticated"

// unauthenticatedDescription is the unauthenticated row's summary in
// [sharedProblems], which describes every operation's 401.
const unauthenticatedDescription = "No valid session identifies a current account. The session cookie is cleared."

// Unauthenticated is the safe response for a missing or invalid
// session.
//
// DESIGN: every response with it clears the session cookie. The access
// check sets the header itself, and the response transformer sets it on a
// handler's response, so a new handler gets it without asking. The
// alternative, a helper each handler returns instead, makes a handler that
// forgets it leave a dead cookie behind.
func Unauthenticated() *Problem {
	return NewProblem(http.StatusUnauthorized, unauthenticatedType, "Sign-in required", "Sign in to continue.")
}
