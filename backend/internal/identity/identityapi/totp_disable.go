package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
)

const (
	totpDisableForbiddenType = httpapi.ProblemPrefix + "totp-disable-forbidden"
	invalidTOTPProofType     = httpapi.ProblemPrefix + "invalid-totp-proof"
	invalidTOTPProofMessage  = "Enter a current authenticator code or an unused backup code."
)

type totpDisableCode struct {
	Code httpapi.SecretText `json:"code" writeOnly:"true" maxLength:"128" doc:"Fresh authenticator code or unused backup code."`
}

func registerTOTPDisable(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID:   "disableTOTP",
		Method:        http.MethodPost,
		Path:          totpPath + "/disable",
		Summary:       "Turn Off Two-Factor",
		Tags:          []string{tagTwoFactor},
		Description:   "Members only. Requires a fresh authenticator code or an unused backup code. Removes the authenticator and all backup codes; existing sessions stay signed in.",
		DefaultStatus: http.StatusOK,
		Responses:     totpDisableResponses(api),
	}, handler.handleDisableTOTP)
}

func (h totpHandler) handleDisableTOTP(ctx context.Context, in *struct{ Body totpDisableCode }) (*httpapi.Output[totpStatus], error) {
	user := currentFrom(ctx).Identity.User
	if err := h.disabler.Disable(ctx, user.ID, in.Body.Code.Text); err != nil {
		return nil, totpDisableProblem(err)
	}

	// Deletion committed; a second status read could fail after a successful action.
	return httpapi.Data(totpStatus{Status: totp.StateOff, BackupCodesLeft: 0}), nil
}

func totpDisableResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusForbidden, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)

	forbidden := responses[strconv.Itoa(http.StatusForbidden)]
	forbidden.Description = "Administrators cannot turn off two-factor authentication."
	forbidden.Content[httpapi.ProblemContentType].Example = totpDisableProblem(totp.ErrDisableForbidden)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No confirmed authenticator is available."
	conflict.Content[httpapi.ProblemContentType].Example = totpDisableProblem(totp.ErrNotOn)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs or second-factor proof are invalid."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"invalidProof": {Value: totpDisableProblem(totp.ErrInvalidCode)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent failed code attempts for this account."
	throttled.Content[httpapi.ProblemContentType].Example = totpThrottleProblem(totp.ErrThrottled)

	return responses
}

func totpDisableProblem(err error) error {
	switch {
	case errors.Is(err, account.ErrUserNotFound):
		return httpapi.Unauthenticated()

	case errors.Is(err, totp.ErrDisableForbidden):
		return httpapi.NewProblem(
			http.StatusForbidden, totpDisableForbiddenType,
			"Two-factor authentication required", "Administrators must keep two-factor authentication enabled.",
		)

	case errors.Is(err, totp.ErrNotOn):
		return httpapi.NewProblem(
			http.StatusConflict, totpNotOnType,
			"Authenticator not enabled", "Two-factor authentication is not enabled for this account.",
		)

	case errors.Is(err, totp.ErrInvalidCode):
		return httpapi.NewProblem(
			http.StatusUnprocessableEntity, invalidTOTPProofType,
			"Invalid second-factor proof", invalidTOTPProofMessage,
			httpapi.InputError{Location: "body.code", Message: invalidTOTPProofMessage},
		)

	default:
		return totpThrottleProblem(err)
	}
}
