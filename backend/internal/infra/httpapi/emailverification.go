package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/emailverification"
	"amplop/internal/identity/systememail"
)

type emailVerificationService interface {
	Request(ctx context.Context, userID int64) (string, error)
	Redeem(ctx context.Context, secret string) error
}

type emailVerificationHandler struct {
	service emailVerificationService
}

func registerEmailVerification(api *API, service emailVerificationService) {
	handler := emailVerificationHandler{service: service}

	registerEmailVerificationRequest(api, handler)
	registerEmailVerificationRedeem(api, handler)
}

// ========================
// Email verification request
// ========================

const (
	emailAlreadyVerifiedType       = ProblemPrefix + "email-already-verified"
	emailVerificationThrottledType = ProblemPrefix + "email-verification-throttled"
	emailNotSentType               = ProblemPrefix + "email-not-sent"
)

type sentEmailVerification struct {
	Address string `json:"address" doc:"Where the link was sent: the account's email address."`
}

func registerEmailVerificationRequest(api *API, handler emailVerificationHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "requestEmailVerification",
		Method:      http.MethodPost,
		Path:        "/account/email-verification",
		Summary:     "Send Verification Link",
		Tags:        []string{tagEmailVerification},
		Description: "Emails the signed-in account a link that verifies its email address. The link expires in 24 hours, and every unexpired link works until one is used. " +
			"At most 3 links are sent in 15 minutes and 10 in 24 hours.",
		Responses: emailVerificationRequestResponses(api),
	}, handler.handleRequestEmailVerification)
}

func (h emailVerificationHandler) handleRequestEmailVerification(ctx context.Context, _ *struct{}) (*Output[sentEmailVerification], error) {
	user := currentFrom(ctx).Identity.User
	address, err := h.service.Request(ctx, user.ID)
	if err != nil {
		return nil, emailVerificationRequestProblem(err)
	}
	return Data(sentEmailVerification{Address: address}), nil
}

func emailVerificationRequestResponses(api *API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusTooManyRequests, http.StatusBadGateway)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The address is already verified, or no system email settings are saved."
	conflict.Content[ProblemContentType].Examples = map[string]*huma.Example{
		"alreadyVerified": {Value: emailVerificationRequestProblem(emailverification.ErrAlreadyVerified)},
		"notConfigured":   {Value: emailVerificationRequestProblem(systememail.ErrNotConfigured)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many links were sent recently."
	throttled.Content[ProblemContentType].Example = emailVerificationRequestProblem(emailverification.ErrThrottled)

	badGateway := responses[strconv.Itoa(http.StatusBadGateway)]
	badGateway.Description = "Sending failed or timed out. The link was saved and counts toward the limit; after a timeout the message may still arrive."
	badGateway.Content[ProblemContentType].Example = emailVerificationRequestProblem(&systememail.SendError{})
	return responses
}

func emailVerificationRequestProblem(err error) error {
	switch {
	// The account was deleted or deactivated after its session was checked.
	case errors.Is(err, account.ErrUserNotFound):
		return Unauthenticated()
	case errors.Is(err, emailverification.ErrAlreadyVerified):
		return NewProblem(http.StatusConflict, emailAlreadyVerifiedType, "Email already verified", "Your email address is already verified.")
	case errors.Is(err, systememail.ErrNotConfigured):
		return NewProblem(http.StatusConflict, systemEmailNotConfiguredType, "System email not configured", "Email can't be sent until an administrator sets up system email.")
	case errors.Is(err, emailverification.ErrThrottled):
		return RetryAfter(NewProblem(http.StatusTooManyRequests, emailVerificationThrottledType, "Too many links", "Too many verification links were sent recently."), err)
	}
	// The server's reason stays in the log; it can name the username.
	if _, ok := errors.AsType[*systememail.SendError](err); ok {
		return emailNotSentProblem()
	}
	return err
}

// emailNotSentProblem returns the 502 problem for a system email that failed
// to send.
func emailNotSentProblem() *Problem {
	return NewProblem(http.StatusBadGateway, emailNotSentType, "Email not sent", "The email could not be sent. Try again later.")
}

// ========================
// Email verification redeem
// ========================

const emailVerificationLinkInvalidType = ProblemPrefix + "email-verification-link-invalid"

type emailVerificationSecret struct {
	Secret string `json:"secret" writeOnly:"true" doc:"The secret= value after # in the emailed link."`
}

// emailVerificationStatus is the result of redeeming a link.
type emailVerificationStatus string

const emailVerificationVerified emailVerificationStatus = "verified"

type emailVerificationResult struct {
	Status emailVerificationStatus `json:"status" enum:"verified"`
}

func registerEmailVerificationRedeem(api *API, handler emailVerificationHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "redeemEmailVerification",
		Method:      http.MethodPost,
		Path:        "/email-verifications/redeem",
		Summary:     "Verify Email Address",
		Tags:        []string{tagEmailVerification},
		Description: "Verifies the email address an emailed link was sent to. Needs no session and signs no one in. Redeeming a link uses up every link sent to that account.",
		Middlewares: huma.Middlewares{WithNoStore},
		Responses:   emailVerificationRedeemResponses(api),
	}, handler.handleRedeemEmailVerification)
}

func (h emailVerificationHandler) handleRedeemEmailVerification(ctx context.Context, in *struct{ Body emailVerificationSecret }) (*Output[emailVerificationResult], error) {
	if err := h.service.Redeem(ctx, in.Body.Secret); err != nil {
		return nil, emailVerificationRedeemProblem(err)
	}
	return Data(emailVerificationResult{Status: emailVerificationVerified}), nil
}

func emailVerificationRedeemResponses(api *API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound)

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The link is unknown, used, expired, or was sent to an address the account no longer has."
	notFound.Content[ProblemContentType].Example = emailVerificationRedeemProblem(emailverification.ErrLinkInvalid)
	return responses
}

func emailVerificationRedeemProblem(err error) error {
	if errors.Is(err, emailverification.ErrLinkInvalid) {
		return NewProblem(http.StatusNotFound, emailVerificationLinkInvalidType, "Link not valid", "This link has expired, was already used, or is not valid. Ask for a new one.")
	}
	return err
}
