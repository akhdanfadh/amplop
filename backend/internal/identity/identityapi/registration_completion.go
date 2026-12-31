package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/maintenance"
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
	Secret   httpapi.SecretText `json:"secret" writeOnly:"true" doc:"The secret= value after # in the emailed link."`
	Email    string             `json:"email" format:"idn-email" minLength:"3" maxLength:"254" doc:"The email the link was sent to, typed by the person using it. Letters A to Z match in either case."`
	Password httpapi.SecretText `json:"password" writeOnly:"true" minLength:"15" maxLength:"128"`
}

type registeredMember struct {
	ID    int64  `json:"id"`
	Email string `json:"email" doc:"The email the link was sent to, for signing in."`
}

func registerRedeemRegistrationLink(api *httpapi.API, handler registrationHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "redeemRegistrationLink",
		Method:      http.MethodPost,
		Path:        registrationRedeemPath,
		Summary:     "Complete Registration",
		Tags:        []string{tagRegistration},
		Description: "Creates a member whose email, the one the link was sent to, is verified, when the email given is that one. " +
			"A link works until it expires or registration closes. Under maintenance every link is refused. Needs no session and signs no one in.",
		DefaultStatus: http.StatusCreated,
		Responses:     redeemRegistrationLinkResponses(api),
	}, handler.handleRedeemRegistrationLink)
}

func (h registrationHandler) handleRedeemRegistrationLink(ctx context.Context, in *struct{ Body newMember }) (*httpapi.Output[registeredMember], error) {
	user, err := h.service.Complete(ctx, registration.CompleteInput{
		Secret:   in.Body.Secret.Text,
		Email:    in.Body.Email,
		Password: in.Body.Password.Text,
	})
	if err != nil {
		return nil, redeemRegistrationLinkProblem(err)
	}
	return httpapi.Data(registeredMember{ID: user.ID.Int64(), Email: user.Email}), nil
}

func redeemRegistrationLinkResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusForbidden, http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity)

	forbidden := responses[strconv.Itoa(http.StatusForbidden)]
	forbidden.Description = "amplop is under maintenance."
	forbidden.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"underMaintenance": {Value: redeemRegistrationLinkProblem(maintenance.ErrActive)},
	}

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The link is unknown or expired."
	notFound.Content[httpapi.ProblemContentType].Example = redeemRegistrationLinkProblem(registration.ErrLinkInvalid)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "Registration is closed, or the email already has an account."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"closed":        {Value: redeemRegistrationLinkProblem(registration.ErrClosed)},
		"accountExists": {Value: redeemRegistrationLinkProblem(registration.ErrAccountExists)},
	}

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs are invalid, or the link was sent to a different email."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"password":      {Value: redeemRegistrationLinkProblem(account.ErrPasswordInvalid)},
		"emailMismatch": {Value: redeemRegistrationLinkProblem(registration.ErrEmailMismatch)},
	}
	return responses
}

func redeemRegistrationLinkProblem(err error) error {
	switch {
	// The contract's limits refuse such a password first; this maps the
	// service's own check.
	case errors.Is(err, account.ErrPasswordInvalid):
		return invalidPasswordProblem("body.password")
	case errors.Is(err, emailaddress.ErrInvalid):
		return httpapi.InvalidEmail("body.email")
	case errors.Is(err, registration.ErrEmailMismatch):
		return linkEmailMismatchProblem()
	case errors.Is(err, maintenance.ErrActive):
		return underMaintenanceProblem("You can't create an account during maintenance. Try again afterwards.")
	case errors.Is(err, registration.ErrLinkInvalid):
		return httpapi.NewProblem(http.StatusNotFound, registrationLinkInvalidType, "Link not valid", "This link has expired or is not valid. Ask for a new one.")
	case errors.Is(err, registration.ErrClosed):
		return httpapi.NewProblem(http.StatusConflict, registrationClosedType, "Registration not open",
			"Registration is closed, and links sent before it closed no longer work.")
	case errors.Is(err, registration.ErrAccountExists):
		return httpapi.NewProblem(http.StatusConflict, registrationAccountExistsType, "Account exists", "This email already has an account. Sign in instead.")
	}
	return err
}
