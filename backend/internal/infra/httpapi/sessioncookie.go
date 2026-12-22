package httpapi

import (
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/util/sensitive"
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

// SessionSecret returns the session cookie's value, or the zero Text
// without one.
func SessionSecret(ctx huma.Context) sensitive.Text {
	cookie, err := huma.ReadCookie(ctx, sessionCookieName)
	if err != nil {
		return sensitive.Text{}
	}
	return sensitive.NewText(cookie.Value)
}

// SessionCookie builds the host-only cookie that gives a browser the
// session with secret for maxAge seconds. It sets each attribute the
// __Host- prefix asks for: the name alone sets none, and a browser refuses
// the cookie without them (MDN, "Set-Cookie", "Cookie prefixes",
// https://developer.mozilla.org/en-US/docs/Web/HTTP/Reference/Headers/Set-Cookie).
func SessionCookie(secret sensitive.Text, maxAge int) http.Cookie {
	return http.Cookie{Name: sessionCookieName, Value: secret.Reveal(), Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

// ClearedSessionCookie builds the cookie that makes a browser drop its
// session cookie. A browser holds it to the __Host- prefix too, so without
// the attributes the prefix asks for (see [SessionCookie]) the session's
// cookie would stay.
func ClearedSessionCookie() http.Cookie {
	return SessionCookie(sensitive.Text{}, -1)
}
