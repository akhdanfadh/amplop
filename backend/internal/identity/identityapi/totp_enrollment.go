package identityapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
)

const (
	totpAlreadyOnType         = httpapi.ProblemPrefix + "totp-already-on"
	totpNotPendingType        = httpapi.ProblemPrefix + "totp-not-pending"
	totpEnrollmentExpiredType = httpapi.ProblemPrefix + "totp-enrollment-expired"
	totpCodeCheckedType       = httpapi.ProblemPrefix + "totp-code-checked"
)

type totpEnrollment struct {
	Secret string `json:"secret" doc:"Manual authenticator enrollment secret. Keep private."`
	URI    string `json:"uri" doc:"Authenticator enrollment URI containing the secret. Keep private."`
}

func registerStartTOTPEnrollment(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID:   "startTOTPEnrollment",
		Method:        http.MethodPost,
		Path:          totpPath,
		Summary:       "Start Two-Factor Enrollment",
		Tags:          []string{tagTwoFactor},
		Description:   "Checks the password, then starts an enrollment, or returns the same secret for one this session started in the last " + duration.Words(totp.EnrollmentLifetime) + ". An older unfinished enrollment, or another session's, is replaced. Both answer 201. Wrong passwords count toward the sign-in limits.",
		DefaultStatus: http.StatusCreated,
		Responses:     startTOTPEnrollmentResponses(api),
	}, handler.handleStartTOTPEnrollment)
}

func (h totpHandler) handleStartTOTPEnrollment(ctx context.Context, in *passwordProofInput[passwordProof]) (*httpapi.Output[totpEnrollment], error) {
	// Check the password before any secret is made or shown: a session cookie
	// alone must not reveal or add an authenticator.
	if err := verifyPasswordProof(ctx, h.sessions, in.Body.CurrentPassword.Text, in.addr); err != nil {
		return nil, err
	}
	current := currentFrom(ctx)
	started, err := h.service.StartEnrollment(ctx, current.Identity.User, current.Session.ID())
	if err != nil {
		return nil, totpEnrollmentProblem(err)
	}
	return httpapi.Data(totpEnrollment{Secret: started.Secret.Reveal(), URI: started.URI.Reveal()}), nil
}

func startTOTPEnrollmentResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "Two-factor authentication is already on, or the enrollment's code was already checked."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"alreadyOn":   {Value: totpEnrollmentProblem(totp.ErrAlreadyOn)},
		"codeChecked": {Value: totpEnrollmentProblem(totp.ErrCodeChecked)},
	}
	responses[strconv.Itoa(http.StatusUnprocessableEntity)].Description = "The request inputs or the password are invalid."
	passwordProofResponses(responses)
	return responses
}

// totpEnrollmentProblem maps enrollment's expected failures, or returns err
// unchanged.
func totpEnrollmentProblem(err error) error {
	switch {
	// The account was deleted or deactivated after its session was checked.
	case errors.Is(err, account.ErrUserNotFound), errors.Is(err, session.ErrUnauthenticated):
		return httpapi.Unauthenticated()
	case errors.Is(err, totp.ErrAlreadyOn):
		return httpapi.NewProblem(http.StatusConflict, totpAlreadyOnType, "Two-factor authentication already on", "An authenticator is already confirmed for this account.")
	case errors.Is(err, totp.ErrNotPending):
		return httpapi.NewProblem(http.StatusConflict, totpNotPendingType, "Enrollment not started", "Start two-factor setup first.")
	case errors.Is(err, totp.ErrEnrollmentExpired):
		return httpapi.NewProblem(http.StatusConflict, totpEnrollmentExpiredType, "Enrollment expired", "This setup expired after "+duration.Words(totp.EnrollmentLifetime)+". Start again.")
	case errors.Is(err, totp.ErrCodeChecked):
		return httpapi.NewProblem(http.StatusConflict, totpCodeCheckedType, "Code already checked", "Your backup codes are waiting. Show them again to finish setup.")
	case errors.Is(err, totp.ErrNotWaiting):
		return notWaitingProblem()
	}
	return err
}

func registerCancelTOTPEnrollment(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID:   "cancelTOTPEnrollment",
		Method:        http.MethodDelete,
		Path:          totpPath + "/enrollment",
		Summary:       "Cancel Two-Factor Enrollment",
		Tags:          []string{tagTwoFactor},
		Description:   "Removes an unfinished enrollment, whichever session started it, and any backup codes waiting. Repeating cancellation succeeds if no factor remains. Confirmed authenticators cannot be canceled; existing sessions stay signed in.",
		DefaultStatus: http.StatusOK,
		Responses:     cancelTOTPEnrollmentResponses(api),
	}, handler.handleCancelTOTPEnrollment)
}

func (h totpHandler) handleCancelTOTPEnrollment(ctx context.Context, _ *struct{}) (*httpapi.Output[totpStatus], error) {
	status, err := h.service.CancelEnrollment(ctx, currentFrom(ctx).Identity.User.ID)
	if err != nil {
		return nil, totpEnrollmentProblem(err)
	}

	return httpapi.Data(totpStatusOf(status)), nil
}

func cancelTOTPEnrollmentResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "Two-factor authentication is already on."
	conflict.Content[httpapi.ProblemContentType].Example = totpEnrollmentProblem(totp.ErrAlreadyOn)
	return responses
}

type totpEnrollmentCode struct {
	// Keep leading zeros; malformed codes within this bound count as attempts.
	Code httpapi.SecretText `json:"code" writeOnly:"true" maxLength:"6" doc:"Code from the authenticator being set up."`
}

func registerCheckTOTPEnrollmentCode(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "checkTOTPEnrollmentCode",
		Method:      http.MethodPost,
		Path:        totpPath + "/enrollment/code",
		Summary:     "Check Two-Factor Enrollment Code",
		Tags:        []string{tagTwoFactor},
		Description: fmt.Sprintf("Checks a %d-digit code from the authenticator being set up, then returns %d backup codes and a one-time token. Two-factor authentication stays off until Finish Two-Factor Enrollment.", totp.CodeDigits, totp.BackupSetSize),
		Responses:   checkTOTPEnrollmentCodeResponses(api),
	}, handler.handleCheckTOTPEnrollmentCode)
}

func (h totpHandler) handleCheckTOTPEnrollmentCode(ctx context.Context, in *struct{ Body totpEnrollmentCode }) (*httpapi.Output[waitingBackupCodes], error) {
	current := currentFrom(ctx)
	codes, err := h.service.VerifyEnrollmentCode(ctx, current.Identity.User.ID, current.Session.ID(), in.Body.Code.Text)
	if err != nil {
		return nil, checkTOTPEnrollmentCodeProblem(err)
	}
	return httpapi.Data(shownCodes(codes, current.Session)), nil
}

func checkTOTPEnrollmentCodeResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No live enrollment awaits a code: this session started none or another replaced it, it expired, its code was already checked, or two-factor authentication is on."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"notPending":        {Value: checkTOTPEnrollmentCodeProblem(totp.ErrNotPending)},
		"enrollmentExpired": {Value: checkTOTPEnrollmentCodeProblem(totp.ErrEnrollmentExpired)},
		"codeChecked":       {Value: checkTOTPEnrollmentCodeProblem(totp.ErrCodeChecked)},
		"alreadyOn":         {Value: checkTOTPEnrollmentCodeProblem(totp.ErrAlreadyOn)},
	}

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs or authenticator code are invalid."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"invalidCode": {Value: checkTOTPEnrollmentCodeProblem(totp.ErrInvalidCode)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent failed code attempts for this account."
	throttled.Content[httpapi.ProblemContentType].Example = totpThrottleProblem(totp.ErrThrottled)
	return responses
}

func checkTOTPEnrollmentCodeProblem(err error) error {
	switch {
	case errors.Is(err, totp.ErrInvalidCode):
		return httpapi.NewProblem(http.StatusUnprocessableEntity, invalidTOTPCodeType, "Invalid authenticator code", pendingTOTPCodeMessage,
			httpapi.InputError{Location: "body.code", Message: pendingTOTPCodeMessage})
	case errors.Is(err, totp.ErrThrottled):
		return totpThrottleProblem(err)
	}
	return totpEnrollmentProblem(err)
}

// totpFinishInput adds the device details the replacement session keeps.
type totpFinishInput struct {
	device session.Device
	Body   backupCodesToken
}

// Resolve reads the device details the replacement session keeps.
func (in *totpFinishInput) Resolve(ctx huma.Context) []error {
	return resolveDevice(ctx, &in.device)
}

type totpFinishOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
	Body      httpapi.Response[totpStatus]
}

func registerFinishTOTPEnrollment(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "finishTOTPEnrollment",
		Method:      http.MethodPost,
		Path:        totpPath + "/enrollment/finish",
		Summary:     "Finish Two-Factor Enrollment",
		Tags:        []string{tagTwoFactor},
		Description: "Call once the person has saved the backup codes. Turns two-factor authentication on, makes the codes active, ends all existing sessions, and issues a replacement session cookie.",
		Responses:   finishTOTPEnrollmentResponses(api),
	}, handler.handleFinishTOTPEnrollment)
}

func (h totpHandler) handleFinishTOTPEnrollment(ctx context.Context, in *totpFinishInput) (*totpFinishOutput, error) {
	current := currentFrom(ctx)
	finished, err := h.sessions.FinishEnrollment(ctx, current, in.Body.Token.Text, in.device)
	if err != nil {
		return nil, totpEnrollmentProblem(err)
	}

	// FinishEnrollment returns only after the factor, backup codes, and
	// session commit.
	return &totpFinishOutput{
		SetCookie: httpapi.SessionCookie(finished.Secret, int(finished.ExpiresAt.Sub(h.now())/time.Second)),
		Body:      httpapi.Data(totpStatus{Status: totp.StateOn, BackupCodesLeft: finished.BackupCodesLeft}).Body,
	}, nil
}

func finishTOTPEnrollmentResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No live enrollment has codes waiting for this token, or two-factor authentication is already on."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"notPending":        {Value: totpEnrollmentProblem(totp.ErrNotPending)},
		"enrollmentExpired": {Value: totpEnrollmentProblem(totp.ErrEnrollmentExpired)},
		"notWaiting":        {Value: totpEnrollmentProblem(totp.ErrNotWaiting)},
		"alreadyOn":         {Value: totpEnrollmentProblem(totp.ErrAlreadyOn)},
	}
	return responses
}

func registerShowWaitingTOTPBackupCodes(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "showWaitingTOTPBackupCodes",
		Method:      http.MethodPost,
		Path:        totpPath + "/backup-codes/waiting",
		Summary:     "Show Waiting Backup Codes",
		Tags:        []string{tagTwoFactor},
		Description: "Checks the password, then returns the backup codes of the unfinished enrollment this session started, waiting to be saved, with a new one-time token that replaces the earlier one. Codes made by Replace Backup Codes are never shown again: once two-factor authentication is on, only a fresh authenticator code makes new ones. Wrong passwords count toward the sign-in limits.",
		Responses:   showWaitingTOTPBackupCodesResponses(api),
	}, handler.handleShowWaitingTOTPBackupCodes)
}

func (h totpHandler) handleShowWaitingTOTPBackupCodes(ctx context.Context, in *passwordProofInput[passwordProof]) (*httpapi.Output[waitingBackupCodes], error) {
	// Check the password before showing codes, as for the enrollment secret.
	if err := verifyPasswordProof(ctx, h.sessions, in.Body.CurrentPassword.Text, in.addr); err != nil {
		return nil, err
	}
	current := currentFrom(ctx)
	codes, err := h.service.ShowWaitingCodes(ctx, current.Identity.User.ID, current.Session.ID())
	if err != nil {
		return nil, totpEnrollmentProblem(err)
	}
	return httpapi.Data(shownCodes(codes, current.Session)), nil
}

func showWaitingTOTPBackupCodesResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No backup codes are waiting for this session, the enrollment they belong to expired, or two-factor authentication is on."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"notWaiting":        {Value: totpEnrollmentProblem(totp.ErrNotWaiting)},
		"enrollmentExpired": {Value: totpEnrollmentProblem(totp.ErrEnrollmentExpired)},
		"alreadyOn":         {Value: totpEnrollmentProblem(totp.ErrAlreadyOn)},
	}
	responses[strconv.Itoa(http.StatusUnprocessableEntity)].Description = "The request inputs or the password are invalid."
	passwordProofResponses(responses)
	return responses
}
