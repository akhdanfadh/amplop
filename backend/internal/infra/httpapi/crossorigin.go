package httpapi

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// withCrossOrigin rejects unsafe cross-origin browser requests before handlers.
// Go validates Fetch Metadata or Origin; writes must include at least one.
func withCrossOrigin() gin.HandlerFunc {
	protection := http.NewCrossOriginProtection()
	return func(ctx *gin.Context) {
		ctx.Writer.Header().Add("Vary", "Sec-Fetch-Site, Origin")
		if !crossOriginChecked(ctx.Request.Method) {
			ctx.Next()
			return
		}

		missingSource := ctx.GetHeader("Sec-Fetch-Site") == "" && ctx.GetHeader("Origin") == ""
		if missingSource || protection.Check(ctx.Request) != nil {
			writeProblem(ctx, crossOriginProblem())
			return
		}

		ctx.Next()
	}
}

// crossOriginChecked reports whether [withCrossOrigin] checks a request
// with method: a write, any method but the safe GET, HEAD, and OPTIONS.
func crossOriginChecked(method string) bool {
	switch method {
	case http.MethodGet, http.MethodHead, http.MethodOptions:
		return false
	}
	return true
}

// crossOriginProblem returns the 403 for a write whose source is missing or
// another site.
func crossOriginProblem() *Problem {
	return NewProblem(http.StatusForbidden, ProblemPrefix+"cross-origin-request",
		"Cross-origin request blocked", "Send this request from the amplop site.")
}
