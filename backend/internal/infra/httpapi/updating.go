package httpapi

import (
	"crypto/sha256"
	_ "embed" // for the page's files
	"encoding/base64"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// notReadyRetry is how long Retry-After asks a client to wait for a copy
// that is not ready, and how long [updatingPage] waits between two
// questions.
//
// The shortest Retry-After can say: a start with nothing to update is over
// sooner.
const notReadyRetry = time.Second

// updatingPage is the page a page load under /api gets on a copy that is not
// ready: it asks the ready check, then loads its address again. Its words
// change when that takes long.
//
// DESIGN: it is the server's own, with a copy of the web app's card, logo,
// and theme rule. The app itself would need its files first. After an
// update their names are new, so the browser has none of them, and a start
// that keeps failing may go away before it has sent them all.
var updatingPage, updatingPolicy = newUpdatingPage()

//go:embed updating.html
var updatingHTML string

//go:embed updating.js
var updatingScript string

// newUpdatingPage returns [updatingPage] and its Content-Security-Policy,
// which allows its own script and style, the ready check, and the icon.
func newUpdatingPage() (page []byte, policy string) {
	script := strings.NewReplacer(
		"{{seconds}}", RetryAfterSeconds(notReadyRetry),
		"{{ready}}", Prefix+readyPath,
		"{{updating}}", updatingType,
		"{{stopping}}", stoppingType,
		"{{notFound}}", notFoundType,
	).Replace(updatingScript)
	sum := sha256.Sum256([]byte(script))
	policy = "" +
		// Nothing but what is named below.
		"default-src 'none'; " +
		// The page's own script, and no other.
		"script-src 'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'; " +
		// The page's own <style>.
		"style-src 'unsafe-inline'; " +
		// The tab's icon.
		"img-src 'self'; " +
		// The ready check.
		"connect-src 'self'; " +
		// No <base> element, which could send relative URLs to another host.
		"base-uri 'none'; " +
		// The page has no form.
		"form-action 'none'; " +
		// No site may frame the page.
		"frame-ancestors 'none'"
	return []byte(strings.Replace(updatingHTML, "{{script}}", script, 1)), policy
}

const updatingType = ProblemPrefix + "updating"

// updatingProblem returns the 503 for a request a copy that is not ready did
// not handle.
func updatingProblem() *Problem {
	return Routine(NewProblem(http.StatusServiceUnavailable, updatingType, "Updating", "amplop is starting or updating. Nothing was changed. Try again in a moment."))
}

// handleUpdating answers every address under /api that no operation takes on
// a copy that is not ready, and 404 elsewhere.
func handleUpdating(ctx *gin.Context) {
	if !IsAPIPath(ctx.Request.URL.Path) {
		handleNoRoute(ctx)
		return
	}
	ctx.Header(RetryAfterHeader, RetryAfterSeconds(notReadyRetry))
	// A page load, e.g. Google sending a member back, would show the problem
	// as text. This page asks the ready check, and loads the address again
	// once the copy is ready.
	if ctx.GetHeader("Sec-Fetch-Dest") == FetchDestDocument {
		problem := updatingProblem()
		ctx.Set(answeredKey{}, problem)
		ctx.Header("Content-Security-Policy", updatingPolicy)
		ctx.Data(problem.Status, "text/html; charset=utf-8", updatingPage)
		ctx.Abort()
		return
	}
	writeProblem(ctx, updatingProblem())
}
