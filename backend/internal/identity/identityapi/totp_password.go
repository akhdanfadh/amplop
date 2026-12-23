package identityapi

import (
	"errors"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/infra/httpapi"
)

const invalidPasswordType = httpapi.ProblemPrefix + "invalid-password"

// invalidPasswordMessage is both the detail and the field message, so a form
// that shows only the field loses nothing.
const invalidPasswordMessage = "Enter your current password."

// passwordProof is a body carrying the account's current password.
type passwordProof struct {
	Password httpapi.SecretText `json:"password" writeOnly:"true" maxLength:"128" doc:"The account's current password."`
}

// passwordProofInput adds the client address the password check counts
// attempts by.
type passwordProofInput struct {
	addr netip.Addr
	Body passwordProof
}

// Resolve fills the client address for throttling using Gin's proxy rules.
func (in *passwordProofInput) Resolve(ctx huma.Context) []error {
	return httpapi.ClientAddr(ctx, &in.addr)
}

// passwordProofResponses adds the password check's failures to responses.
func passwordProofResponses(responses map[string]*huma.Response) {
	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs or the password are invalid."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"invalidPassword": {Value: passwordProblem(account.ErrInvalidCredentials)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent wrong passwords for this account from this address."
	throttled.Content[httpapi.ProblemContentType].Example = throttleProblem(session.ErrThrottled)
}

// passwordProblem maps the password check's failures, or returns err
// unchanged.
func passwordProblem(err error) error {
	switch {
	case errors.Is(err, account.ErrInvalidCredentials):
		return httpapi.NewProblem(http.StatusUnprocessableEntity, invalidPasswordType, "Incorrect password", invalidPasswordMessage,
			httpapi.InputError{Location: "body.password", Message: invalidPasswordMessage})
	// The account was deactivated after its session was checked.
	case errors.Is(err, account.ErrDeactivated), errors.Is(err, account.ErrUserNotFound):
		return httpapi.Unauthenticated()
	}
	return throttleProblem(err)
}
