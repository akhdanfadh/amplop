package httpapi

import (
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
)

// accessKey names the shared operation metadata entry for required access.
const accessKey = "access"

// sessionKey identifies the checked session and identity in the request context.
type sessionKey struct{}

// withAccess enforces each operation's access level before parsing its inputs.
// Missing or invalid access metadata requires admin access.
func withAccess(api huma.API, service sessionService) func(huma.Context, func(huma.Context)) {
	return func(ctx huma.Context, next func(huma.Context)) {
		op := ctx.Operation()
		if !needsSession(op) {
			next(ctx)
			return
		}
		level := operationAccess(op)

		// Keep account-specific responses out of browser and proxy HTTP caches.
		ctx.SetHeader("Cache-Control", "no-store")
		cookie, cookieErr := huma.ReadCookie(ctx, sessionCookieName)
		var current session.Authenticated
		err := session.ErrUnauthenticated
		if cookieErr == nil && cookie.Value != "" {
			current, err = service.Current(ctx.Context(), cookie.Value)
		}
		if errors.Is(err, session.ErrUnauthenticated) {
			cleared := sessionCookie("", -1)
			ctx.AppendHeader("Set-Cookie", cleared.String())
			writeProblem(humagin.Unwrap(ctx), unauthenticatedProblem())
			return
		}
		if err != nil {
			huma.WriteErr(api, ctx, http.StatusInternalServerError, "Session check failed.", err) //nolint:errcheck // WriteErr prints a failed write to stderr itself.
			return
		}

		identity := current.Identity
		known := identity.Access >= session.AccessEnrollment && identity.Access <= session.AccessAdmin && knownRole(identity)
		// An administrator without two-factor authentication may only set it up.
		if known && needsTOTP(op) && identity.User.Role == account.RoleAdmin && identity.TOTPRequired {
			writeProblem(humagin.Unwrap(ctx), totpRequiredProblem())
			return
		}
		if !known || identity.Access < level || (adminOnly(op) && identity.User.Role != account.RoleAdmin) {
			writeProblem(humagin.Unwrap(ctx), forbiddenProblem())
			return
		}
		next(huma.WithValue(ctx, sessionKey{}, current))
	}
}

// operationAccess returns op's required access level from its metadata.
// Missing or invalid metadata requires admin access.
func operationAccess(op *huma.Operation) session.Access {
	level, ok := op.Metadata[accessKey].(session.Access)
	if !ok || level < session.AccessPublic || level > session.AccessAdmin {
		return session.AccessAdmin
	}
	return level
}

// needsSession reports whether [withAccess] refuses a request to op without
// a session.
func needsSession(op *huma.Operation) bool {
	return operationAccess(op) > session.AccessPublic
}

// needsTOTP reports whether [withAccess] refuses an administrator without
// confirmed two-factor authentication on op.
func needsTOTP(op *huma.Operation) bool {
	return operationAccess(op) > session.AccessEnrollment
}

// adminOnly reports whether [withAccess] refuses a member on op with
// forbidden.
//
// DESIGN: no other operation can answer forbidden, because no session
// [withAccess] gets reaches its other forbidden refusals: an administrator
// without two-factor authentication has enrollment access and is refused
// with totp-required first, and a session of an unknown role fails the
// session check before access is compared.
func adminOnly(op *huma.Operation) bool {
	return operationAccess(op) == session.AccessAdmin
}

// memberAllowed reports whether identity may use member operations.
func memberAllowed(identity session.Identity) bool {
	return identity.Access >= session.AccessMember && identity.Access <= session.AccessAdmin && knownRole(identity)
}

// knownRole reports whether identity's role is one access checks know.
func knownRole(identity session.Identity) bool {
	return identity.User.Role == account.RoleMember || identity.User.Role == account.RoleAdmin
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

// totpRequiredProblem is the response for an administrator without
// confirmed TOTP, whose session may only set it up.
func totpRequiredProblem() *problem {
	return newProblem(http.StatusForbidden, problemPrefix+"totp-required",
		"TOTP required", "Set up two-factor authentication to continue.")
}

// forbiddenProblem is the response for an account without the required access.
func forbiddenProblem() *problem {
	return newProblem(http.StatusForbidden, problemPrefix+"forbidden",
		"Access denied", "You do not have access to this operation.")
}
