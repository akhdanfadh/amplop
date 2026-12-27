package httpapi

import (
	"errors"
	"net/http"
	"reflect"
	"strconv"
	"strings"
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
			return unmappedProblem(&huma.ErrorModel{
				Status: status,
				Detail: message,
				Errors: errorDetails(errs),
			})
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
				busy.timedOut, busy.cause = true, rawCause(raw)
				return busy
			case clientClosed(ctx.Context(), errs):
				closed := clientClosedProblem()
				closed.cause = rawCause(raw)
				return closed
			}
			return huma.NewError(status, message, errs...)
		}
	})
}

// unmappedProblem returns the problem for an answer Huma built from raw: a
// 500 holds its cause, for the log, and a 4xx holds raw, for the client.
func unmappedProblem(raw *huma.ErrorModel) *Problem {
	p := requestProblem(raw.Status)
	p.mapped = false
	// The problem's status, not raw's: requestProblem makes a 500 of one it
	// has no problem for, e.g. a 502.
	if p.Status == http.StatusInternalServerError {
		p.cause = rawCause(raw)
		return p
	}
	p.raw = raw
	return p
}

// errorDetails preserves structured input details through [huma.ErrorDetailer].
// A [Problem] that holds a cause supplies that, and any other error its
// text, for the log; nil entries are skipped.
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

		// A problem among an input's errors hands on its cause, for the log:
		// its Error is the public text.
		if problem, ok := err.(*Problem); ok && problem.cause != nil {
			details = append(details, &huma.ErrorDetail{Message: problem.cause.Error()})
			continue
		}

		details = append(details, &huma.ErrorDetail{Message: err.Error()})
	}

	return details
}

// normalizeError applies our safety policy before Huma serializes a response.
// It keeps mapped problems, sanitizes others, and passes success bodies through.
// An unauthenticated problem also clears the session cookie, and a request
// that timed out, or one [ServiceBusy] answers, gets Retry-After set. The
// problem, with its cause, is kept for the request's log line.
func normalizeError(api huma.API, ctx huma.Context, value any, timeout time.Duration) any {
	p, ok := value.(*Problem)
	if !ok {
		// A helper may have created this error before New installed the hooks.
		raw, legacy := value.(*huma.ErrorModel)
		if !legacy {
			return value
		}
		p = unmappedProblem(raw)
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
		ctx.SetHeader(RetryAfterHeader, RetryAfterSeconds(timeout))
		return p
	}
	if p.mapped {
		return p
	}

	out := *p
	out.Errors = nil
	if out.Status == http.StatusInternalServerError {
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

// rawCause returns the error behind an answer Huma built from raw, for the
// log: its errors' texts, or its message without one.
func rawCause(raw *huma.ErrorModel) error {
	var causes []string
	for _, detail := range raw.Errors {
		// Huma's text about an input, which has a location, can quote what
		// was sent.
		if detail == nil || detail.Location != "" {
			continue
		}
		causes = append(causes, detail.Message)
	}
	if len(causes) == 0 {
		return errors.New(raw.Detail)
	}
	return errors.New(strings.Join(causes, "; "))
}
