package httpapi

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"

	"amplop/internal/infra/webapp"
)

// ServeWebApp serves build on every GET or HEAD outside /api. There, other
// methods get a 405 and paths build has nothing for get the API's 404.
// Call before serving requests.
func (a *API) ServeWebApp(build *webapp.Build) {
	a.router.NoRoute(func(ctx *gin.Context) {
		handleWebApp(ctx, build, a.noRoute)
	})
}

// handleWebApp answers a request no API route matched with build, or with
// the API's 404 or 405. A path under /api gets noRoute.
func handleWebApp(ctx *gin.Context, build *webapp.Build, noRoute gin.HandlerFunc) {
	if IsAPIPath(ctx.Request.URL.Path) {
		noRoute(ctx)
		return
	}
	if ctx.Request.Method != http.MethodGet && ctx.Request.Method != http.MethodHead {
		ctx.Header("Allow", "GET, HEAD")
		writeProblem(ctx, requestProblem(http.StatusMethodNotAllowed))
		return
	}
	// Gin presets 404 for a request no route matched; a response build
	// writes without a status gets the usual 200 instead.
	ctx.Status(http.StatusOK)
	if !build.Serve(ctx.Writer, ctx.Request) {
		handleNoRoute(ctx)
	}
}

// IsAPIPath reports whether urlPath is /api or under /api/: the server
// answers every such path with the API, a problem where no operation takes it
// or, for a page load on a copy that is not ready, a page that waits, and
// never with the web app.
func IsAPIPath(urlPath string) bool {
	// Gin routes //api/v0/health to no API route; it is still not a page.
	urlPath = "/" + strings.TrimLeft(urlPath, "/")
	// Later versions, e.g. /api/v1, belong to the API too.
	return urlPath == "/api" || strings.HasPrefix(urlPath, "/api/")
}
