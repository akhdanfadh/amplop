package identityapi

import (
	"context"
	"net/http"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/sensitive"
)

const (
	sessionsPath                = "/sessions"
	currentSessionPath          = sessionsPath + "/current"
	otherSessionsPath           = sessionsPath + "/others"
	challengeCookieName         = "__Host-amplop-challenge"
	challengeSecuritySchemeName = "challengeCookie"
	accountDeactivatedType      = httpapi.ProblemPrefix + "account-deactivated"
)

// sessionService is the session behavior called by these HTTP operations.
type sessionService interface {
	StartSignIn(ctx context.Context, email string, password sensitive.Text, device session.Device) (session.SignedIn, error)
	Current(ctx context.Context, secret sensitive.Text) (session.Authenticated, error)
	SignOut(ctx context.Context, ref session.Reference) error
	List(ctx context.Context, current session.Authenticated) ([]session.Listed, error)
	End(ctx context.Context, current session.Authenticated, id uuid.UUID) error
	EndOthers(ctx context.Context, current session.Authenticated) (int, error)
}

type codeSignInService interface {
	Complete(ctx context.Context, challenge, code sensitive.Text, device session.Device) (session.Issued, error)
}

// sessionHandler holds the session operations' service dependencies.
type sessionHandler struct {
	service sessionService
	codes   codeSignInService
	now     func() time.Time // counts the cookies' lifetimes
}

// registerSession adds sign-in, current account, sign-out, and the operations
// that list and end the user's sessions.
func registerSession(api *httpapi.API, service sessionService, codes codeSignInService, now func() time.Time) {
	api.AddSecurityScheme(challengeSecuritySchemeName, &huma.SecurityScheme{
		Type: "apiKey", In: "cookie", Name: challengeCookieName,
		Description: "Temporary password proof. Grants no session access.",
	})

	handler := sessionHandler{service: service, codes: codes, now: now}
	registerSignIn(api, handler)
	registerCodeSignIn(api, handler)
	registerCurrentSession(api, handler)
	registerSignOut(api, handler)
	registerSessionList(api, handler)
	registerSessionEnd(api, handler)
	registerOtherSessionsEnd(api, handler)
}

// accountDeactivatedProblem returns both sign-in steps' answer for a
// deactivated account. Only someone who proved the password receives it.
func accountDeactivatedProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusForbidden, accountDeactivatedType, "Account deactivated", "This account is deactivated. Ask your administrator.")
}

// challengeCookie builds the cookie that gives a browser the challenge with
// secret for maxAge seconds. It has the session cookie's attributes.
func challengeCookie(secret sensitive.Text, maxAge int) http.Cookie {
	cookie := httpapi.SessionCookie(secret, maxAge)
	cookie.Name = challengeCookieName
	return cookie
}

// clearedChallengeCookie builds the cookie that makes a browser drop its
// challenge.
func clearedChallengeCookie() http.Cookie {
	cookie := httpapi.ClearedSessionCookie()
	cookie.Name = challengeCookieName
	return cookie
}
