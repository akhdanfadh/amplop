package identityapi

import (
	"context"
	"net/http"
	"net/netip"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

const (
	totpPath            = "/totp"
	invalidTOTPCodeType = httpapi.ProblemPrefix + "invalid-totp-code"
	totpNotOnType       = httpapi.ProblemPrefix + "totp-not-on"
	notWaitingType      = httpapi.ProblemPrefix + "backup-codes-not-waiting"

	// A refused code's detail is also its field's message, so a form that
	// shows only the field loses nothing. Enrollment names the new entry:
	// an app may still hold one from an earlier enrollment, whose codes fail.
	pendingTOTPCodeMessage   = "Enter the current code from the authenticator entry you just added."
	confirmedTOTPCodeMessage = "Enter a current code from your authenticator app."
)

type totpService interface {
	Status(ctx context.Context, userID memberid.ID) (totp.Status, error)
	Start(ctx context.Context, user account.User, password sensitive.Text, addr netip.Addr) (totp.Started, error)
	VerifyCode(ctx context.Context, userID memberid.ID, code sensitive.Text) (totp.Codes, error)
	ShowWaiting(ctx context.Context, user account.User, password sensitive.Text, addr netip.Addr) (totp.Codes, error)
	Cancel(ctx context.Context, userID memberid.ID) error
}

type enrollmentService interface {
	FinishEnrollment(ctx context.Context, current session.Authenticated, token sensitive.Text, device session.Device) (session.Finished, error)
}

type backupService interface {
	Replace(ctx context.Context, userID memberid.ID, code sensitive.Text) (totp.Codes, error)
	Finish(ctx context.Context, userID memberid.ID, token sensitive.Text) (int, error)
}

type disableService interface {
	Disable(ctx context.Context, userID memberid.ID, code sensitive.Text) error
}

type totpHandler struct {
	service    totpService
	enrollment enrollmentService
	backups    backupService
	disabler   disableService
	now        func() time.Time // counts the session cookie's lifetime
}

func registerTOTP(api *httpapi.API, service totpService, enrollment enrollmentService, backups backupService, disabler disableService, now func() time.Time) {
	handler := totpHandler{
		service:    service,
		enrollment: enrollment,
		backups:    backups,
		disabler:   disabler,
		now:        now,
	}

	registerTOTPStatus(api, handler)
	registerTOTPEnrollment(api, handler)
	registerTOTPCancellation(api, handler)
	registerTOTPCodeCheck(api, handler)
	registerTOTPFinish(api, handler)
	registerWaitingBackupCodes(api, handler)
	registerBackupReplacement(api, handler)
	registerBackupReplacementFinish(api, handler)
	registerTOTPDisable(api, handler)
}

type waitingBackupCodes struct {
	BackupCodes []string `json:"backupCodes" nullable:"false" minItems:"10" maxItems:"10" doc:"Not active yet. Save these codes, then send the token to Finish."`
	Token       string   `json:"token" doc:"One-time token that activates these codes. Keep private; showing the codes again replaces it."`
}

// shownCodes returns the answer that shows codes.
func shownCodes(codes totp.Codes) waitingBackupCodes {
	shown := make([]string, len(codes.Codes))
	for i, code := range codes.Codes {
		shown[i] = code.Reveal()
	}
	return waitingBackupCodes{BackupCodes: shown, Token: codes.Token.Reveal()}
}

type backupCodesToken struct {
	// randomsecret tokens are 43 characters; 64 bounds the body (amplop's choice).
	Token httpapi.SecretText `json:"token" writeOnly:"true" maxLength:"64" doc:"The one-time token that came with the waiting backup codes."`
}

// notWaitingProblem is the answer when no backup codes wait for a token.
func notWaitingProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusConflict, notWaitingType, "Backup codes not waiting", "These backup codes are no longer waiting to be saved.")
}
