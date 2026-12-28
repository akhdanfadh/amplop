package httpapi

import (
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"amplop/internal/util/clientprefix"
	"amplop/internal/util/microtime"
)

// withRequestLog logs one line per request after it completes: an error
// for a 500, a warning for any other 5xx and for a 429, unless its problem
// is marked [Routine], and info otherwise. A request answered with a
// problem names it, and the member when the operation needs a session and
// one was found; one answered with a 5xx or a 499 adds the error behind it,
// as err, and one a limit refused adds [refusalAttrs]. The path excludes the
// query string, which may carry secrets.
//
// A request that was only told the copy's state ([toldState]) has no line.
// Nor has an answer its handler cuts off midway, with [http.ErrAbortHandler]
// (#46 tracks giving it one).
func withRequestLog(logger *slog.Logger) gin.HandlerFunc {
	return func(ctx *gin.Context) {
		start := microtime.Now()
		ctx.Next()

		status := ctx.Writer.Status()
		problem := answeredProblem(ctx)
		if toldState(ctx.Request.Method, ctx.Request.URL.Path, status, problem) {
			return
		}
		level := slog.LevelInfo
		switch {
		case status == http.StatusTooManyRequests && !problem.routine:
			level = slog.LevelWarn
		case status == http.StatusInternalServerError:
			level = slog.LevelError
		// amplop chose any other 5xx for a failure it foresaw, e.g. a mail
		// server that does not answer.
		case status > http.StatusInternalServerError && !problem.routine:
			level = slog.LevelWarn
		}

		attrs := []slog.Attr{
			slog.String("method", ctx.Request.Method),
			slog.String("path", ctx.Request.URL.Path),
			slog.Int("status", status),
			slog.Duration("duration", time.Since(start)),
		}
		if problem.Type != "" {
			attrs = append(attrs, slog.String("problem", strings.TrimPrefix(problem.Type, ProblemPrefix)))
			if caller, ok := ctx.Get(callerKey{}); ok {
				attrs = append(attrs, slog.Any("user_id", caller.(Caller).MemberID))
			}
			if problem.cause != nil {
				attrs = append(attrs, slog.Any("err", problem.cause))
			}
		}
		if status == http.StatusTooManyRequests {
			attrs = append(attrs, refusalAttrs(ctx)...)
		}
		logger.LogAttrs(ctx.Request.Context(), level, "request", attrs...)
	}
}

// toldState reports whether a request was only told the copy's state: a
// health check that got its own answer, or a GET that a copy that is not
// ready did not handle.
//
// DESIGN: Docker, a proxy, and a page that waits ask again and again. A line
// for each would bury the ones that say why a copy does not serve,
// and tells nothing new: the copy logs itself when it becomes ready and when
// it stops. A refused write keeps its line, since a member may ask what
// became of it. So does any other answer to a health check, e.g. the 405 of
// a monitor that asks with HEAD.
func toldState(method, path string, status int, problem Problem) bool {
	if method != http.MethodGet {
		return false
	}
	if problem.Type == updatingType || problem.Type == stoppingType {
		return true
	}
	return status == http.StatusOK && (path == Prefix+healthPath || path == Prefix+readyPath)
}

// refusalAttrs returns what an operator needs to act on a request a limit
// refused: how long until it may be sent again, and the client as the limits
// count it. It leaves out what the request lacks.
func refusalAttrs(ctx *gin.Context) []slog.Attr {
	var attrs []slog.Attr
	// Every limit's answer says its wait there, whichever code refused.
	if seconds, err := strconv.Atoi(ctx.Writer.Header().Get(RetryAfterHeader)); err == nil {
		attrs = append(attrs, slog.Duration("wait", time.Duration(seconds)*time.Second))
	}
	if client, err := clientprefix.Parse(selectedAddr(ctx)); err == nil {
		attrs = append(attrs, slog.String("client", client.String()))
	}
	return attrs
}
