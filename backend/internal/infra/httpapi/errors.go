package httpapi

import (
	"log/slog"
	"net/http"
	"reflect"
	"strconv"
	"sync"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/danielgtaylor/huma/v2/adapters/humagin"
)

// ProblemResponses returns a Problem Details response for each of an
// operation's own statuses, the ones its handler answers, described by
// the status's name until the operation describes it. A 429 or 503 also
// documents Retry-After. The closing pass adds the statuses sent from
// outside the handler.
//
// NOTE: never set [huma.Operation.Errors]: once it lists anything, Huma
// adds a 500, and a 422 for an operation with a body or path parameters,
// and writes a bare response for each status listed, replacing the
// response this helper set for it.
func (a *API) ProblemResponses(statuses ...int) map[string]*huma.Response {
	return problemResponses(a.api, statuses...)
}

// problemResponses is [API.ProblemResponses] for the closing pass, which
// holds the Huma API.
func problemResponses(api huma.API, statuses ...int) map[string]*huma.Response {
	schema := api.OpenAPI().Components.Schemas.Schema(reflect.TypeFor[Problem](), true, "")
	responses := map[string]*huma.Response{}
	for _, status := range statuses {
		responses[strconv.Itoa(status)] = &huma.Response{Description: http.StatusText(status)}
	}
	// A 429 is a refused attempt, which says when to retry.
	if throttled, ok := responses[strconv.Itoa(http.StatusTooManyRequests)]; ok {
		throttled.Headers = map[string]*huma.Param{RetryAfterHeader: {
			Description: "Seconds until one more attempt fits every limit, rounded up.",
			Required:    true,
			Schema:      &huma.Schema{Type: huma.TypeInteger, Minimum: new(1.0)},
		}}
	}
	// So is a 503, which says when to try again.
	if busy, ok := responses[strconv.Itoa(http.StatusServiceUnavailable)]; ok {
		busy.Headers = map[string]*huma.Param{RetryAfterHeader: {
			Description: "Seconds to wait before trying again.",
			Required:    true,
			Schema:      &huma.Schema{Type: huma.TypeInteger, Minimum: new(1.0)},
		}}
	}
	for _, response := range responses {
		response.Content = map[string]*huma.MediaType{
			ProblemContentType: {Schema: schema},
		}
	}

	return responses
}

var errorSetup sync.Once

// configureErrors installs Huma's error constructor once before API creation.
// Runtime errors and exported schemas then share our public model.
func configureErrors() {
	errorSetup.Do(func() {
		configureValidation()
		huma.NewError = func(status int, message string, errs ...error) huma.StatusError {
			out := requestProblem(status)
			out.mapped = false
			out.raw = &huma.ErrorModel{
				Status: status,
				Detail: message,
				Errors: errorDetails(errs),
			}
			return out
		}
		// Huma builds a handler's unexpected error here, with the request,
		// and sends the status of what this returns.
		huma.NewErrorWithContext = func(ctx huma.Context, status int, message string, errs ...error) huma.StatusError {
			if status != http.StatusInternalServerError {
				return huma.NewError(status, message, errs...)
			}
			raw := &huma.ErrorModel{Status: status, Detail: message, Errors: errorDetails(errs)}
			switch {
			case requestTimedOut(ctx.Context(), errs):
				busy := serviceBusyProblem()
				busy.timedOut, busy.raw = true, raw
				return busy
			case clientClosed(ctx.Context(), errs):
				closed := clientClosedProblem()
				closed.clientGone, closed.raw = true, raw
				return closed
			}
			return huma.NewError(status, message, errs...)
		}
	})
}

// errorDetails preserves structured input details through [huma.ErrorDetailer].
// A [Problem] that still holds the message it was built with supplies that,
// and any other error its text, for the log; nil entries are skipped.
func errorDetails(errs []error) []*huma.ErrorDetail {
	var details []*huma.ErrorDetail
	for _, err := range errs {
		if err == nil {
			continue
		}

		if detailed, ok := err.(huma.ErrorDetailer); ok {
			details = append(details, detailed.ErrorDetail())
			continue
		}

		// A problem among an input's errors hands on the message it was built
		// with, for the log: its Error is the public text.
		if problem, ok := err.(*Problem); ok && problem.raw != nil {
			details = append(details, &huma.ErrorDetail{Message: problem.raw.Detail})
			continue
		}

		details = append(details, &huma.ErrorDetail{Message: err.Error()})
	}

	return details
}

// normalizeError applies our safety policy before Huma serializes a response.
// It keeps mapped problems, sanitizes others, and passes success bodies through.
// An unauthenticated problem also clears the session cookie, a request
// that timed out, or one [ServiceBusy] answers, gets its cause logged and
// Retry-After set, and one whose client left is logged as such, not as an
// unexpected error. The problem is kept for the request's log line.
func normalizeError(logger *slog.Logger, api huma.API, ctx huma.Context, value any, timeout time.Duration) any {
	p, ok := value.(*Problem)
	if !ok {
		// A helper may have created this error before New installed the hooks.
		raw, legacy := value.(*huma.ErrorModel)
		if !legacy {
			return value
		}
		p = requestProblem(raw.Status)
		p.mapped, p.raw = false, raw
	}
	humagin.Unwrap(ctx).Set(answeredKey{}, p)
	// A session that ended after withAccess checked it, e.g. from another
	// browser, is cleared like one it refused. Huma sends the headers after
	// this hook runs.
	if p.Type == unauthenticatedType {
		cleared := ClearedSessionCookie()
		ctx.AppendHeader("Set-Cookie", cleared.String())
	}
	if p.timedOut {
		logCause(ctx, logger, p.raw, slog.LevelWarn, "request timed out")
		ctx.SetHeader(RetryAfterHeader, RetryAfterSeconds(timeout))
		return p
	}
	if p.clientGone {
		logCause(ctx, logger, p.raw, slog.LevelInfo, "client closed request")
		return p
	}
	if p.mapped {
		return p
	}

	out := *p
	out.Errors = nil
	if out.Status == http.StatusInternalServerError {
		logCause(ctx, logger, p.raw, slog.LevelError, "unexpected error")
		return &out
	}

	// Build public input details without Huma's rejected values or raw text.
	seen := map[InputError]struct{}{}
	for _, detail := range p.raw.Errors {
		if detail == nil || detail.Location == "" {
			continue
		}
		input := publicInputError(api, ctx, detail)
		if _, duplicate := seen[input]; duplicate {
			continue
		}
		seen[input] = struct{}{}
		out.Errors = append(out.Errors, input)
	}

	return &out
}

// logCause writes technical causes to the server log at level with msg and
// the request ID. Without detailed causes, it logs the original message
// instead.
func logCause(ctx huma.Context, logger *slog.Logger, raw *huma.ErrorModel, level slog.Level, msg string) {
	logged := false
	for _, cause := range raw.Errors {
		if cause == nil {
			continue
		}
		logger.LogAttrs(ctx.Context(), level, msg, slog.String("err", cause.Message))
		logged = true
	}
	if !logged {
		logger.LogAttrs(ctx.Context(), level, msg, slog.String("err", raw.Detail))
	}
}
