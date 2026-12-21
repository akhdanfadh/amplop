package identityapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
)

type emailVerificationHandler struct {
	service *emailverification.Service
}

func registerEmailVerification(api *httpapi.API, service *emailverification.Service) {
	handler := emailVerificationHandler{service: service}

	registerEmailVerificationRequest(api, handler)
	registerEmailVerificationRedeem(api, handler)
}

const (
	emailAlreadyVerifiedType       = httpapi.ProblemPrefix + "email-already-verified"
	emailVerificationThrottledType = httpapi.ProblemPrefix + "email-verification-throttled"
)

type sentEmailVerification struct {
	Address string `json:"address" doc:"Where the link was sent: the account's email address."`
}

func registerEmailVerificationRequest(api *httpapi.API, handler emailVerificationHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "requestEmailVerification",
		Method:      http.MethodPost,
		Path:        "/account/email-verification",
		Summary:     "Send Verification Link",
		Tags:        []string{tagEmailVerification},
		Description: fmt.Sprintf("Emails the signed-in account a link that verifies its email address. The link expires in %s, and every unexpired link works until one is used. "+
			"At most %d links are sent in %s and %d in %s.",
			duration.Words(emailverification.LinkLifetime),
			emailverification.MaxBurstLinks, duration.Words(emailverification.BurstWindow),
			emailverification.MaxDailyLinks, duration.Words(emailverification.DailyWindow)),
		Responses: emailVerificationRequestResponses(api),
	}, handler.handleRequestEmailVerification)
}

func (h emailVerificationHandler) handleRequestEmailVerification(ctx context.Context, _ *struct{}) (*httpapi.Output[sentEmailVerification], error) {
	address, err := h.service.Request(ctx, currentFrom(ctx).Identity.User.ID)
	if err != nil {
		return nil, emailVerificationRequestProblem(err)
	}
	return httpapi.Data(sentEmailVerification{Address: address}), nil
}

func emailVerificationRequestResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusTooManyRequests, http.StatusBadGateway)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The address is already verified, or no system email settings are saved."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"alreadyVerified": {Value: emailVerificationRequestProblem(emailverification.ErrAlreadyVerified)},
		"notConfigured":   {Value: emailVerificationRequestProblem(systememail.ErrNotConfigured)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many links were sent recently."
	throttled.Content[httpapi.ProblemContentType].Example = emailVerificationRequestProblem(emailverification.ErrThrottled)

	badGateway := responses[strconv.Itoa(http.StatusBadGateway)]
	badGateway.Description = "Sending failed or timed out. The link was saved and counts toward the limit; after a timeout the message may still arrive."
	badGateway.Content[httpapi.ProblemContentType].Example = emailVerificationRequestProblem(&systememail.SendError{})
	return responses
}

func emailVerificationRequestProblem(err error) error {
	switch {
	// The account was deleted or deactivated after its session was checked.
	case errors.Is(err, account.ErrUserNotFound):
		return httpapi.Unauthenticated()
	case errors.Is(err, emailverification.ErrAlreadyVerified):
		return httpapi.NewProblem(http.StatusConflict, emailAlreadyVerifiedType, "Email already verified", "Your email address is already verified.")
	case errors.Is(err, systememail.ErrNotConfigured):
		return httpapi.NewProblem(http.StatusConflict, systemEmailNotConfiguredType, "System email not configured", "Email can't be sent until an administrator sets up system email.")
	case errors.Is(err, emailverification.ErrThrottled):
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, emailVerificationThrottledType, "Too many links", "Too many verification links were sent recently."), err)
	}
	// The server's reason stays in the log; it can name the username.
	if _, ok := errors.AsType[*systememail.SendError](err); ok {
		return emailNotSentProblem()
	}
	return err
}

const emailVerificationLinkInvalidType = httpapi.ProblemPrefix + "email-verification-link-invalid"

type emailVerificationSecret struct {
	Secret httpapi.SecretText `json:"secret" writeOnly:"true" doc:"The secret= value after # in the emailed link."`
}

// emailVerificationStatus is the result of redeeming a link.
type emailVerificationStatus string

const emailVerificationVerified emailVerificationStatus = "verified"

type emailVerificationResult struct {
	Status emailVerificationStatus `json:"status" enum:"verified"`
}

func registerEmailVerificationRedeem(api *httpapi.API, handler emailVerificationHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "redeemEmailVerification",
		Method:      http.MethodPost,
		Path:        "/email-verifications/redeem",
		Summary:     "Verify Email Address",
		Tags:        []string{tagEmailVerification},
		Description: "Verifies the email address an emailed link was sent to. Needs no session and signs no one in. Redeeming a link uses up every link sent to that account.",
		Responses:   emailVerificationRedeemResponses(api),
	}, handler.handleRedeemEmailVerification)
}

func (h emailVerificationHandler) handleRedeemEmailVerification(ctx context.Context, in *struct{ Body emailVerificationSecret }) (*httpapi.Output[emailVerificationResult], error) {
	if err := h.service.Redeem(ctx, in.Body.Secret.Text); err != nil {
		return nil, emailVerificationRedeemProblem(err)
	}
	return httpapi.Data(emailVerificationResult{Status: emailVerificationVerified}), nil
}

func emailVerificationRedeemResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound)

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The link is unknown, used, expired, was sent to an address the account no longer has, or belongs to a deactivated account."
	notFound.Content[httpapi.ProblemContentType].Example = emailVerificationRedeemProblem(emailverification.ErrLinkInvalid)
	return responses
}

func emailVerificationRedeemProblem(err error) error {
	if errors.Is(err, emailverification.ErrLinkInvalid) {
		return httpapi.NewProblem(http.StatusNotFound, emailVerificationLinkInvalidType, "Link not valid", "This link has expired, was already used, or is not valid. Ask for a new one.")
	}
	return err
}
