package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/duration"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/sensitive"
)

const (
	invalidCredentialsType = httpapi.ProblemPrefix + "invalid-credentials"
	passwordExpiredType    = httpapi.ProblemPrefix + "password-expired"
	recoveryRequiredType   = httpapi.ProblemPrefix + "administrator-recovery-required"
)

// newSession is the sign-in request body. Password creation rules do not apply.
type newSession struct {
	Email    string             `json:"email" format:"idn-email" minLength:"3" maxLength:"254" doc:"Letters A to Z match in either case."`
	Password httpapi.SecretText `json:"password" writeOnly:"true" maxLength:"128"`
}

// sessionInput combines credentials with the requesting browser's details.
type sessionInput struct {
	Body   newSession
	device session.Device
	// replaced is the session cookie's value; zero when there is none.
	replaced sensitive.Text
}

// Resolve reads the session cookie and the device details: the User-Agent and
// the client address, used for throttling and kept by a new session.
// Huma calls it automatically after parsing the request, before the handler.
func (in *sessionInput) Resolve(ctx huma.Context) []error {
	in.replaced = httpapi.SessionSecret(ctx)
	return resolveDevice(ctx, &in.device)
}

// signInResult tells the browser which sign-in step to display next.
type signInResult struct {
	Step session.SignInStep `json:"step" enum:"complete,totp"`
}

// sessionOutput carries the next sign-in step and browser cookie changes.
type sessionOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      httpapi.Response[signInResult]
}

// registerCreateSession adds password sign-in.
func registerCreateSession(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID:   "createSession",
		Method:        http.MethodPost,
		Path:          sessionsPath,
		Summary:       "Sign In",
		Tags:          []string{tagSessions},
		Description:   "Checks the email and password. An account without a confirmed authenticator is signed in; one with an authenticator gets step totp and a challenge cookie instead, and Sign In with Code finishes the sign-in. Signing in ends the session whose cookie the request carried, whichever account it belongs to; step totp ends none.",
		DefaultStatus: http.StatusCreated,
		// The session cookie is read when there is one: the empty entry makes it
		// optional (OpenAPI 3.1, "Operation Object", security).
		Security:  []map[string][]string{{}, {httpapi.SessionScheme: {}}},
		Responses: createSessionResponses(api),
	}, handler.handleCreateSession)
}

// handleCreateSession issues the cookie for the next sign-in step.
func (h sessionHandler) handleCreateSession(ctx context.Context, in *sessionInput) (*sessionOutput, error) {
	issued, err := h.service.StartSignIn(ctx, session.SignInInput{
		Email:    in.Body.Email,
		Password: in.Body.Password.Text,
		Device:   in.device,
		Replaced: in.replaced,
	})
	if err != nil {
		return nil, createSessionProblem(err)
	}

	maxAge := int(issued.ExpiresAt.Sub(h.now()) / time.Second)
	var cookies []http.Cookie

	switch issued.Step {
	case session.SignInStepComplete:
		cookies = []http.Cookie{httpapi.SessionCookie(issued.Secret, maxAge), clearedChallengeCookie()}
	case session.SignInStepTOTP:
		// A session the browser has stays until the code is right.
		cookies = []http.Cookie{challengeCookie(issued.Secret, maxAge)}
	}

	return &sessionOutput{
		SetCookie: cookies,
		Body:      httpapi.Data(signInResult{Step: issued.Step}).Body,
	}, nil
}

// createSessionResponses documents credential, deactivated-account,
// under-maintenance, expired-password, and throttle failures.
func createSessionResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests)

	unauthorized := responses[strconv.Itoa(http.StatusUnauthorized)]
	unauthorized.Description = "The email or password is incorrect. For up to " + duration.Words(session.RestoreExplainedFor) + " after a restore expired passwords, the detail also says so, the same for every address."
	unauthorized.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"wrongPassword": {Value: createSessionProblem(account.ErrInvalidCredentials)},
		"afterRestore":  {Value: createSessionProblem(session.ErrInvalidAfterRestore)},
	}

	forbidden := responses[strconv.Itoa(http.StatusForbidden)]
	forbidden.Description = "The password is right, but an administrator has deactivated the account, or it is a member's and amplop is under maintenance, or it has expired: a member replaces it through a reset link (password-expired), an administrator by amplop recover-admin on the server or, once maintenance has ended, through a reset link to a verified address (administrator-recovery-required)."
	forbidden.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"deactivated":      {Value: accountDeactivatedProblem()},
		"underMaintenance": {Value: createSessionProblem(maintenance.ErrActive)},
		"passwordExpired":  {Value: createSessionProblem(account.ErrPasswordExpired)},
		"recoveryRequired": {Value: createSessionProblem(account.ErrRecoveryRequired)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent sign-in failures from this address."
	throttled.Content[httpapi.ProblemContentType].Example = throttleProblem(session.ErrThrottled)

	return responses
}

// createSessionProblem maps expected credential and throttle failures to safe
// text. A wrong password that may be right from before a restore
// ([session.ErrInvalidAfterRestore]) keeps the type and also says so.
func createSessionProblem(err error) error {
	// First: it is [account.ErrInvalidCredentials] too.
	if errors.Is(err, session.ErrInvalidAfterRestore) {
		return httpapi.NewProblem(http.StatusUnauthorized, invalidCredentialsType, "Sign-in failed", "The email or password is incorrect. amplop was recently restored from a backup, so your password might no longer work. If you haven't chosen a new one since, reset your password.")
	}
	if errors.Is(err, account.ErrInvalidCredentials) {
		return httpapi.NewProblem(http.StatusUnauthorized, invalidCredentialsType, "Sign-in failed", "The email or password is incorrect.")
	}
	if errors.Is(err, account.ErrDeactivated) {
		return accountDeactivatedProblem()
	}
	if errors.Is(err, maintenance.ErrActive) {
		return underMaintenanceProblem("You can't sign in during maintenance. Try again later.")
	}
	if errors.Is(err, account.ErrPasswordExpired) {
		return httpapi.NewProblem(http.StatusForbidden, passwordExpiredType, "Password expired", "Your password no longer works, because amplop was restored from a backup. Choose a new one through a link sent to your email address.")
	}
	if errors.Is(err, account.ErrRecoveryRequired) {
		return httpapi.NewProblem(http.StatusForbidden, recoveryRequiredType, "Administrator recovery required", `Your password no longer works, because amplop was restored from a backup. To set a new one, see "Administrator recovery" in amplop's self-hosting guide.`)
	}
	if errors.Is(err, emailaddress.ErrInvalid) {
		return httpapi.InvalidEmail("body.email")
	}

	return throttleProblem(err)
}

const (
	invalidChallengeType  = httpapi.ProblemPrefix + "sign-in-challenge-invalid"
	invalidSignInCodeType = httpapi.ProblemPrefix + "invalid-sign-in-code"
)

type newCodeSession struct {
	Code httpapi.SecretText `json:"code" writeOnly:"true" maxLength:"128" doc:"Authenticator code or unused backup code."`
}

type codeSessionInput struct {
	challenge sensitive.Text
	device    session.Device
	// replaced is the session cookie's value; zero when there is none.
	replaced sensitive.Text
	Body     newCodeSession
}

// Resolve reads the challenge and session cookies without making them client
// arguments.
// The new session keeps this request's device details, not the password step's.
func (in *codeSessionInput) Resolve(ctx huma.Context) []error {
	cookie, err := huma.ReadCookie(ctx, challengeCookieName)
	if err == nil {
		in.challenge = sensitive.NewText(cookie.Value)
	}
	in.replaced = httpapi.SessionSecret(ctx)
	return resolveDevice(ctx, &in.device)
}

func registerCreateSessionWithCode(api *httpapi.API, handler sessionHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID:   "createSessionWithCode",
		Method:        http.MethodPost,
		Path:          sessionsPath + "/totp",
		Summary:       "Sign In with Code",
		Tags:          []string{tagSessions},
		Description:   "Completes a sign-in that needs a second factor, with an authenticator code or a backup code. Ends the session whose cookie the request carried, if any, as Sign In does.",
		DefaultStatus: http.StatusCreated,
		Security: []map[string][]string{
			{challengeSecuritySchemeName: {}},
			{challengeSecuritySchemeName: {}, httpapi.SessionScheme: {}},
		},
		Responses: createSessionWithCodeResponses(api),
	}, handler.handleCreateSessionWithCode)
}

func (h sessionHandler) handleCreateSessionWithCode(ctx context.Context, in *codeSessionInput) (*sessionOutput, error) {
	issued, err := h.service.CompleteSignIn(ctx, session.CodeSignInInput{
		Challenge: in.challenge,
		Code:      in.Body.Code.Text,
		Device:    in.device,
		Replaced:  in.replaced,
	})
	if err != nil {
		problem := createSessionWithCodeProblem(err)
		if errors.Is(err, session.ErrInvalidChallenge) || errors.Is(err, account.ErrDeactivated) {
			// Discard proof that can't complete, so the browser starts again
			// with a password.
			cleared := clearedChallengeCookie()
			return nil, huma.ErrorWithHeaders(problem, http.Header{"Set-Cookie": {cleared.String()}})
		}
		return nil, problem
	}

	// Replace password proof with the committed session.
	return &sessionOutput{
		SetCookie: []http.Cookie{
			httpapi.SessionCookie(issued.Secret, int(issued.ExpiresAt.Sub(h.now())/time.Second)),
			clearedChallengeCookie(),
		},
		Body: httpapi.Data(signInResult{Step: issued.Step}).Body,
	}, nil
}

func createSessionWithCodeResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusTooManyRequests)

	unauthorized := responses[strconv.Itoa(http.StatusUnauthorized)]
	unauthorized.Description = "The challenge is missing, expired, consumed, or exhausted. Enter the password again."
	unauthorized.Content[httpapi.ProblemContentType].Example = createSessionWithCodeProblem(session.ErrInvalidChallenge)

	forbidden := responses[strconv.Itoa(http.StatusForbidden)]
	forbidden.Description = "An administrator deactivated the account after the password step. The challenge is discarded."
	forbidden.Content[httpapi.ProblemContentType].Example = createSessionWithCodeProblem(account.ErrDeactivated)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs or second-factor code are invalid."
	invalid.Content[httpapi.ProblemContentType].Example = createSessionWithCodeProblem(totp.ErrInvalidCode)

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent failed code attempts for this account."
	throttled.Content[httpapi.ProblemContentType].Example = totpThrottleProblem(totp.ErrThrottled)

	return responses
}

func createSessionWithCodeProblem(err error) error {
	switch {
	case errors.Is(err, account.ErrDeactivated):
		return accountDeactivatedProblem()
	case errors.Is(err, session.ErrInvalidChallenge):
		return httpapi.NewProblem(
			http.StatusUnauthorized, invalidChallengeType,
			"Sign in again", "Enter your email and password to start sign-in again.",
		)
	case errors.Is(err, totp.ErrInvalidCode):
		return httpapi.NewProblem(
			http.StatusUnprocessableEntity, invalidSignInCodeType,
			"Invalid sign-in code", "Enter a current authenticator code or an unused backup code.",
			httpapi.InputError{
				Location: "body.code",
				Message:  "Enter a current authenticator code or an unused backup code.",
			},
		)
	default:
		return totpThrottleProblem(err)
	}
}
