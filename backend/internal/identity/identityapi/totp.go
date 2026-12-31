package identityapi

import (
	"net/http"
	"time"

	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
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

type totpHandler struct {
	service  *totp.Service
	sessions *session.Service // checks the password, and finishes an enrollment, which replaces the session
	now      func() time.Time // counts the session cookie's lifetime
}

func registerTOTP(api *httpapi.API, sessions *session.Service, service *totp.Service, now func() time.Time) {
	handler := totpHandler{service: service, sessions: sessions, now: now}

	registerGetTOTPStatus(api, handler)
	registerStartTOTPEnrollment(api, handler)
	registerCancelTOTPEnrollment(api, handler)
	registerCheckTOTPEnrollmentCode(api, handler)
	registerFinishTOTPEnrollment(api, handler)
	registerShowWaitingTOTPBackupCodes(api, handler)
	registerReplaceTOTPBackupCodes(api, handler)
	registerFinishTOTPBackupCodeReplacement(api, handler)
	registerDisableTOTP(api, handler)
	registerStopTOTPOffer(api, handler)
}

type waitingBackupCodes struct {
	BackupCodes []string  `json:"backupCodes" nullable:"false" minItems:"10" maxItems:"10" doc:"Not active yet. Save these codes, then send the token to Finish."`
	Token       string    `json:"token" doc:"One-time token that activates these codes. Keep private; showing the codes again replaces it."`
	ExpiresAt   time.Time `json:"expiresAt" doc:"Until when this session can finish with these codes."`
}

// shownCodes returns the answer that shows codes to the session of ref.
func shownCodes(codes totp.Codes, ref session.Reference) waitingBackupCodes {
	shown := make([]string, len(codes.Codes))
	for i, code := range codes.Codes {
		shown[i] = code.Reveal()
	}
	// The earlier of two ends: a setup can be finished only by the session that
	// started it, and that session can end before the setup does.
	expiresAt := codes.ExpiresAt
	if ref.ExpiresAt().Before(expiresAt) {
		expiresAt = ref.ExpiresAt()
	}
	return waitingBackupCodes{BackupCodes: shown, Token: codes.Token.Reveal(), ExpiresAt: expiresAt}
}

type backupCodesToken struct {
	// randomsecret tokens are 43 characters; 64 bounds the body (amplop's choice).
	Token httpapi.SecretText `json:"token" writeOnly:"true" maxLength:"64" doc:"The one-time token that came with the waiting backup codes."`
}

// notWaitingProblem is the answer when no backup codes wait for a token.
func notWaitingProblem() *httpapi.Problem {
	return httpapi.NewProblem(http.StatusConflict, notWaitingType, "Backup codes not waiting", "These backup codes are no longer waiting to be saved.")
}
