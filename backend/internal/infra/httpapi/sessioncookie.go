package httpapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"
)

const (
	// SessionScheme names the session cookie's security scheme.
	SessionScheme     = "sessionCookie"
	sessionCookieName = "__Host-amplop-session"
)

// addSessionScheme documents the session cookie, which every operation
// beyond the public ones lists.
func (a *API) addSessionScheme() {
	a.AddSecurityScheme(SessionScheme, &huma.SecurityScheme{
		Type: "apiKey", In: "cookie", Name: sessionCookieName,
		Description: "Browser session cookie issued after complete sign-in. Browsers send it automatically on subsequent requests.",
	})
}

// SessionSecret returns the session cookie's value, or "" without one.
func SessionSecret(ctx huma.Context) string {
	cookie, err := huma.ReadCookie(ctx, sessionCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// SessionCookie builds a host-only cookie for issuing or clearing a session.
func SessionCookie(secret string, maxAge int) http.Cookie {
	return http.Cookie{Name: sessionCookieName, Value: secret, Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}
