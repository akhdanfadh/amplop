package identityapi

import (
	"net/http"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/restorenotice"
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

// sessionHandler holds what the session operations use.
type sessionHandler struct {
	service        *session.Service
	restoreNotices *restorenotice.Service
	now            func() time.Time // counts the cookies' lifetimes
}

// registerSession adds sign-in, current account, sign-out, and the operations
// that list and end the user's sessions.
func registerSession(api *httpapi.API, service *session.Service, restoreNotices *restorenotice.Service, now func() time.Time) {
	api.AddSecurityScheme(challengeSecuritySchemeName, &huma.SecurityScheme{
		Type: "apiKey", In: "cookie", Name: challengeCookieName,
		Description: "Temporary password proof. Grants no session access.",
	})

	handler := sessionHandler{service: service, restoreNotices: restoreNotices, now: now}
	registerCreateSession(api, handler)
	registerCreateSessionWithCode(api, handler)
	registerGetCurrentSession(api, handler)
	registerDeleteCurrentSession(api, handler)
	registerListSessions(api, handler)
	registerDeleteSession(api, handler)
	registerDeleteOtherSessions(api, handler)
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
