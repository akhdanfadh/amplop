package identityapi

import (
	"errors"
	"net/http"

	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
)

const signInThrottledType = httpapi.ProblemPrefix + "sign-in-throttled"

// throttleProblem maps shared setup and sign-in throttling to safe text, with
// a Retry-After header when err carries a wait.
func throttleProblem(err error) error {
	if errors.Is(err, session.ErrThrottled) {
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, signInThrottledType, "Too many attempts", "Too many failed attempts."), err)
	}

	return err
}
