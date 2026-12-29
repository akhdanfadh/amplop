package identityapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
)

type totpReplacementCode struct {
	Code httpapi.SecretText `json:"code" writeOnly:"true" maxLength:"6" doc:"Fresh code from the confirmed authenticator."`
}

func registerReplaceTOTPBackupCodes(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "replaceTOTPBackupCodes",
		Method:      http.MethodPost,
		Path:        totpPath + "/backup-codes",
		Summary:     "Replace Backup Codes",
		Tags:        []string{tagTwoFactor},
		Description: fmt.Sprintf("Requires a fresh %d-digit authenticator code. Returns %d new backup codes and a one-time token, in this answer only: nothing shows them again. The old codes keep working until Finish Backup Code Replacement, within %s. Existing sessions stay signed in.", totp.CodeDigits, totp.BackupSetSize, duration.Words(totp.EnrollmentLifetime)),
		Responses:   replaceTOTPBackupCodesResponses(api),
	}, handler.handleReplaceTOTPBackupCodes)
}

func (h totpHandler) handleReplaceTOTPBackupCodes(ctx context.Context, in *struct{ Body totpReplacementCode }) (*httpapi.Output[waitingBackupCodes], error) {
	current := currentFrom(ctx)
	codes, err := h.service.ReplaceBackupCodes(ctx, current.Identity.User.ID, in.Body.Code.Text)
	if err != nil {
		return nil, backupReplacementProblem(err)
	}
	return httpapi.Data(shownCodes(codes, current.Session)), nil
}

func replaceTOTPBackupCodesResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No confirmed authenticator is available."
	conflict.Content[httpapi.ProblemContentType].Example = backupReplacementProblem(totp.ErrNotOn)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs or authenticator code are invalid."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"invalidCode": {Value: backupReplacementProblem(totp.ErrInvalidCode)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent failed code attempts for this account."
	throttled.Content[httpapi.ProblemContentType].Example = totpThrottleProblem(totp.ErrThrottled)

	return responses
}

func backupReplacementProblem(err error) error {
	switch {
	case errors.Is(err, account.ErrUserNotFound):
		return httpapi.Unauthenticated()

	case errors.Is(err, totp.ErrNotOn):
		return httpapi.NewProblem(
			http.StatusConflict, totpNotOnType,
			"Authenticator not enabled", "Turn on two-factor authentication before replacing backup codes.",
		)

	case errors.Is(err, totp.ErrInvalidCode):
		return httpapi.NewProblem(
			http.StatusUnprocessableEntity, invalidTOTPCodeType,
			"Invalid authenticator code", confirmedTOTPCodeMessage,
			httpapi.InputError{Location: "body.code", Message: confirmedTOTPCodeMessage},
		)

	case errors.Is(err, totp.ErrNotWaiting):
		return notWaitingProblem()

	default:
		return totpThrottleProblem(err)
	}
}

func registerFinishTOTPBackupCodeReplacement(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "finishTOTPBackupCodeReplacement",
		Method:      http.MethodPost,
		Path:        totpPath + "/backup-codes/finish",
		Summary:     "Finish Backup Code Replacement",
		Tags:        []string{tagTwoFactor},
		Description: "Call once the person has saved the new backup codes. Makes them active and ends the old ones. Existing sessions stay signed in.",
		Responses:   finishTOTPBackupCodeReplacementResponses(api),
	}, handler.handleFinishTOTPBackupCodeReplacement)
}

func (h totpHandler) handleFinishTOTPBackupCodeReplacement(ctx context.Context, in *struct{ Body backupCodesToken }) (*httpapi.Output[totpStatus], error) {
	user := currentFrom(ctx).Identity.User
	active, err := h.service.FinishReplacement(ctx, user.ID, in.Body.Token.Text)
	if err != nil {
		return nil, backupReplacementProblem(err)
	}
	return httpapi.Data(totpStatus{Status: totp.StateOn, BackupCodesLeft: active}), nil
}

func finishTOTPBackupCodeReplacementResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No new backup codes wait for this token, or two-factor authentication is off."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"notWaiting": {Value: backupReplacementProblem(totp.ErrNotWaiting)},
		"notOn":      {Value: backupReplacementProblem(totp.ErrNotOn)},
	}
	return responses
}
