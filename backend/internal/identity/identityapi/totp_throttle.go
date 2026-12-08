package identityapi

import (
	"errors"
	"net/http"

	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
)

const totpThrottledType = httpapi.ProblemPrefix + "totp-throttled"

// totpThrottleProblem maps code throttling to safe text, with a Retry-After
// header when err carries a wait.
func totpThrottleProblem(err error) error {
	if errors.Is(err, totp.ErrThrottled) {
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, totpThrottledType, "Too many code attempts", "Too many failed code attempts."), err)
	}

	return err
}
