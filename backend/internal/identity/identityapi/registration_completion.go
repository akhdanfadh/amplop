package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/registration"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/emailaddress"
)

const (
	registrationLinkInvalidType   = httpapi.ProblemPrefix + "registration-link-invalid"
	registrationAccountExistsType = httpapi.ProblemPrefix + "registration-account-exists"
)

// newMember is the completion request body.
type newMember struct {
	Secret   string `json:"secret" writeOnly:"true" doc:"The secret= value after # in the emailed link."`
	Email    string `json:"email" format:"idn-email" minLength:"3" maxLength:"254" doc:"The email the link was sent to, typed by the person using it. Letters A to Z match in either case."`
	Password string `json:"password" writeOnly:"true" minLength:"15" maxLength:"128"`
}

type registeredMember struct {
	ID    int64  `json:"id"`
	Email string `json:"email" doc:"The email the link was sent to, for signing in."`
}

func registerRegistrationComplete(api *httpapi.API, handler registrationHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "redeemRegistrationLink",
		Method:      http.MethodPost,
		Path:        registrationRedeemPath,
		Summary:     "Complete Registration",
		Tags:        []string{tagRegistration},
		Description: "Creates a member whose email, the one the link was sent to, is verified, when the email given is that one. " +
			"Uses up every link sent to that email. Needs no session and signs no one in.",
		DefaultStatus: http.StatusCreated,
		Responses:     registrationCompleteResponses(api),
	}, handler.handleRedeemRegistrationLink)
}

func (h registrationHandler) handleRedeemRegistrationLink(ctx context.Context, in *struct{ Body newMember }) (*httpapi.Output[registeredMember], error) {
	user, err := h.completion.Complete(ctx, in.Body.Secret, in.Body.Email, in.Body.Password)
	if err != nil {
		return nil, registrationCompleteProblem(err)
	}
	return httpapi.Data(registeredMember{ID: user.ID.Int64(), Email: user.Email}), nil
}

func registrationCompleteResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity)

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The link is unknown, used, or expired."
	notFound.Content[httpapi.ProblemContentType].Example = registrationCompleteProblem(registration.ErrLinkInvalid)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "Registration is closed or paused, or the email already has an account."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"closed":        {Value: registrationCompleteProblem(registration.ErrClosed)},
		"accountExists": {Value: registrationCompleteProblem(registration.ErrAccountExists)},
	}

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs are invalid, or the link was sent to a different email."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"password":      {Value: registrationCompleteProblem(account.ErrPasswordInvalid)},
		"emailMismatch": {Value: registrationCompleteProblem(registration.ErrEmailMismatch)},
	}
	return responses
}

func registrationCompleteProblem(err error) error {
	switch {
	// Huma's length check refuses almost every such password first; the
	// service's rule decides the rest.
	case errors.Is(err, account.ErrPasswordInvalid):
		return invalidPasswordProblem("body.password")
	case errors.Is(err, emailaddress.ErrInvalid):
		return httpapi.InvalidEmail("body.email")
	case errors.Is(err, registration.ErrEmailMismatch):
		return linkEmailMismatchProblem()
	case errors.Is(err, registration.ErrLinkInvalid):
		return httpapi.NewProblem(http.StatusNotFound, registrationLinkInvalidType, "Link not valid", "This link has expired, was already used, or is not valid. Ask for a new one.")
	case errors.Is(err, registration.ErrClosed):
		// Pausing keeps links, so this one may work again; closing deletes
		// them, so a new one is needed.
		return httpapi.NewProblem(http.StatusConflict, registrationClosedType, "Registration not open",
			"Registration is not open right now. Try this link again later; if it no longer works, ask for a new one.")
	case errors.Is(err, registration.ErrAccountExists):
		return httpapi.NewProblem(http.StatusConflict, registrationAccountExistsType, "Account exists", "This email already has an account. Sign in instead.")
	}
	return err
}
