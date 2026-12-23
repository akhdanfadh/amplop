package identityapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/netip"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/registration"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
	"amplop/internal/util/emailaddress"
)

const (
	registrationClosedType    = httpapi.ProblemPrefix + "registration-closed"
	registrationThrottledType = httpapi.ProblemPrefix + "registration-throttled"
)

// registrationRequestStatus is the one answer every accepted request gets.
type registrationRequestStatus string

const registrationRequested registrationRequestStatus = "requested"

// newRegistrationRequest is the request body.
type newRegistrationRequest struct {
	Email string `json:"email" format:"idn-email" minLength:"3" maxLength:"254" doc:"Letters A to Z are saved in lowercase."`
}

// registrationRequestInput combines the email with the resolved client
// address.
type registrationRequestInput struct {
	Body newRegistrationRequest
	addr netip.Addr
}

// Resolve fills the client address for throttling.
// Huma calls it automatically after parsing the request, before the handler.
func (in *registrationRequestInput) Resolve(ctx huma.Context) []error {
	return httpapi.ClientAddr(ctx, &in.addr)
}

type registrationRequestResult struct {
	Status registrationRequestStatus `json:"status" enum:"requested" doc:"The same for every accepted request, so it does not tell whether the email has an account."`
}

func registerRequestRegistrationLink(api *httpapi.API, handler registrationHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "requestRegistrationLink",
		Method:      http.MethodPost,
		Path:        registrationLinksPath,
		Summary:     "Send Registration Link",
		Tags:        []string{tagRegistration},
		Description: fmt.Sprintf("An email without an account gets a link that expires in %s; an email with an account gets a notice instead. "+
			"An email that got %d messages in %s or %d in %s gets nothing. While sending works, the response is the same in every case. "+
			"One client may ask %d times in %s, and everyone together %d times in %s.",
			duration.Words(registration.LinkLifetime),
			registration.MaxBurstEmails, duration.Words(registration.BurstWindow),
			registration.MaxDailyEmails, duration.Words(registration.DailyWindow),
			registration.MaxClientRequests, duration.Words(registration.ClientWindow),
			registration.MaxInstanceRequests, duration.Words(registration.InstanceWindow)),
		Responses: requestRegistrationLinkResponses(api),
	}, handler.handleRequestRegistrationLink)
}

func (h registrationHandler) handleRequestRegistrationLink(ctx context.Context, in *registrationRequestInput) (*httpapi.Output[registrationRequestResult], error) {
	if err := h.service.Request(ctx, in.Body.Email, in.addr); err != nil {
		return nil, requestRegistrationLinkProblem(err)
	}
	return httpapi.Data(registrationRequestResult{Status: registrationRequested}), nil
}

func requestRegistrationLinkResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests, http.StatusBadGateway)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "Registration is closed, or paused until the system email settings pass a test."
	conflict.Content[httpapi.ProblemContentType].Example = requestRegistrationLinkProblem(registration.ErrClosed)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The email is not valid."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"invalidEmail": {Value: requestRegistrationLinkProblem(emailaddress.ErrInvalid)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "This client, or everyone together, asked for too many registration emails recently."
	throttled.Content[httpapi.ProblemContentType].Example = requestRegistrationLinkProblem(registration.ErrThrottled)

	badGateway := responses[strconv.Itoa(http.StatusBadGateway)]
	badGateway.Description = "Sending failed or timed out. A link was saved and counts toward the limits; after a timeout the message may still arrive."
	badGateway.Content[httpapi.ProblemContentType].Example = requestRegistrationLinkProblem(&systememail.SendError{})
	return responses
}

func requestRegistrationLinkProblem(err error) error {
	switch {
	case errors.Is(err, emailaddress.ErrInvalid):
		return httpapi.InvalidEmail("body.email")
	case errors.Is(err, registration.ErrClosed):
		return httpapi.NewProblem(http.StatusConflict, registrationClosedType, "Registration not open", "Registration is not open right now.")
	case errors.Is(err, registration.ErrThrottled):
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, registrationThrottledType, "Too many registration requests", "Too many registration requests were made recently."), err)
	}
	// The server's reason stays in the log; it can name the username.
	if _, ok := errors.AsType[*systememail.SendError](err); ok {
		return emailNotSentProblem()
	}
	return err
}
