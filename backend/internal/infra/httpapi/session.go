package httpapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/identity/totp"
	"amplop/internal/util/emailaddress"
)

const (
	sessionsPath       = "/sessions"
	currentSessionPath = sessionsPath + "/current"
	otherSessionsPath  = sessionsPath + "/others"
	// SessionScheme names the session cookie's security scheme.
	SessionScheme               = "sessionCookie"
	sessionCookieName           = "__Host-amplop-session"
	challengeCookieName         = "__Host-amplop-challenge"
	challengeSecuritySchemeName = "challengeCookie"
	accountDeactivatedType      = ProblemPrefix + "account-deactivated"
)

// sessionService is the session behavior called by these HTTP operations.
type sessionService interface {
	StartSignIn(ctx context.Context, email, password string, device session.Device) (session.SignedIn, error)
	Current(ctx context.Context, secret string) (session.Authenticated, error)
	SignOut(ctx context.Context, ref session.Reference) error
	List(ctx context.Context, current session.Authenticated) ([]session.Listed, error)
	End(ctx context.Context, current session.Authenticated, id uuid.UUID) error
	EndOthers(ctx context.Context, current session.Authenticated) (int, error)
}

type codeSignInService interface {
	Complete(ctx context.Context, secret, code string, device session.Device) (session.Issued, error)
}

// sessionHandler holds the session operations' service dependencies.
type sessionHandler struct {
	service sessionService
	codes   codeSignInService
	now     func() time.Time // counts the cookies' lifetimes
}

// registerSession adds sign-in, current account, sign-out, and the operations
// that list and end the user's sessions.
func registerSession(api *API, service sessionService, codes codeSignInService, now func() time.Time) {
	api.AddSecurityScheme(SessionScheme, &huma.SecurityScheme{
		Type: "apiKey", In: "cookie", Name: sessionCookieName,
		Description: "Browser session cookie issued after complete sign-in. Browsers send it automatically on subsequent requests.",
	})

	api.AddSecurityScheme(challengeSecuritySchemeName, &huma.SecurityScheme{
		Type: "apiKey", In: "cookie", Name: challengeCookieName,
		Description: "Temporary password proof. Grants no session access.",
	})

	handler := sessionHandler{service: service, codes: codes, now: now}
	registerSignIn(api, handler)
	registerCodeSignIn(api, handler)
	registerCurrentSession(api, handler)
	registerSignOut(api, handler)
	registerSessionList(api, handler)
	registerSessionEnd(api, handler)
	registerOtherSessionsEnd(api, handler)
}

// accountDeactivatedProblem returns both sign-in steps' answer for a
// deactivated account. Only someone who proved the password receives it.
func accountDeactivatedProblem() *Problem {
	return NewProblem(http.StatusForbidden, accountDeactivatedType, "Account deactivated", "This account is deactivated. Ask your administrator.")
}

// SessionSecret returns the session cookie's value, or "" without one.
func SessionSecret(ctx huma.Context) string {
	cookie, err := huma.ReadCookie(ctx, sessionCookieName)
	if err != nil {
		return ""
	}
	return cookie.Value
}

// SessionCookie builds a host-only cookie for issuing or clearing a session.
func SessionCookie(secret string, maxAge int) http.Cookie {
	return http.Cookie{Name: sessionCookieName, Value: secret, Path: "/", Secure: true,
		HttpOnly: true, SameSite: http.SameSiteLaxMode, MaxAge: maxAge}
}

// WithNoStore is operation middleware that keeps the response out of browser
// and proxy caches, for a public operation that answers account data, e.g.
// sign-in: the access check sets the header only for the others. It runs
// before input validation, so failures carry it too.
func WithNoStore(ctx huma.Context, next func(huma.Context)) {
	ctx.SetHeader("Cache-Control", "no-store")
	next(ctx)
}

func challengeCookie(secret string, maxAge int) http.Cookie {
	cookie := SessionCookie(secret, maxAge)
	cookie.Name = challengeCookieName
	return cookie
}

// ========================
// Sign-in
// ========================

const invalidCredentialsType = ProblemPrefix + "invalid-credentials"

// newSession is the sign-in request body. Password creation rules do not apply.
type newSession struct {
	Email    string `json:"email" format:"idn-email" minLength:"3" maxLength:"254" doc:"Letters A to Z match in either case."`
	Password string `json:"password" writeOnly:"true" maxLength:"128"`
}

// sessionInput combines credentials with the requesting browser's details.
type sessionInput struct {
	Body   newSession
	device session.Device
}

// Resolve reads the device details: the User-Agent and the client address
// Gin's proxy rules select, used for throttling and kept by a new session.
// Huma calls it automatically after parsing the request, before the handler.
func (in *sessionInput) Resolve(ctx huma.Context) []error {
	return resolveDevice(ctx, &in.device)
}

// signInResult tells the browser which sign-in step to display next.
type signInResult struct {
	Step session.SignInStep `json:"step" enum:"complete,totp"`
}

// sessionOutput carries the next sign-in step and browser cookie changes.
type sessionOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      Response[signInResult]
}

// registerSignIn adds password sign-in.
func registerSignIn(api *API, handler sessionHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID:   "createSession",
		Method:        http.MethodPost,
		Path:          sessionsPath,
		Summary:       "Sign In",
		Tags:          []string{tagSessions},
		Description:   "Checks the email and password. An account without a confirmed authenticator is signed in; one with an authenticator gets step totp and a challenge cookie instead, and Sign In with Code finishes the sign-in.",
		Middlewares:   huma.Middlewares{WithNoStore},
		DefaultStatus: http.StatusCreated,
		Responses:     signInResponses(api),
	}, handler.handleCreateSession)
}

// handleCreateSession issues the cookie for the next sign-in step.
func (h sessionHandler) handleCreateSession(ctx context.Context, in *sessionInput) (*sessionOutput, error) {
	issued, err := h.service.StartSignIn(ctx, in.Body.Email, in.Body.Password, in.device)
	if err != nil {
		return nil, signInProblem(err)
	}

	// The browser should keep only the proof cookie for the current step.
	maxAge := int(issued.ExpiresAt.Sub(h.now()) / time.Second)
	var cookies []http.Cookie

	switch issued.Step {
	case session.SignInStepComplete:
		cookies = []http.Cookie{SessionCookie(issued.Secret, maxAge), challengeCookie("", -1)}
	case session.SignInStepTOTP:
		cookies = []http.Cookie{challengeCookie(issued.Secret, maxAge), SessionCookie("", -1)}
	default:
		return nil, errors.New("invalid sign-in result step")
	}

	return &sessionOutput{
		SetCookie: cookies,
		Body:      Data(signInResult{Step: issued.Step}).Body,
	}, nil
}

// signInResponses documents credential, deactivated-account, and throttle
// failures.
func signInResponses(api *API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusUnauthorized, http.StatusForbidden, http.StatusTooManyRequests)

	unauthorized := responses[strconv.Itoa(http.StatusUnauthorized)]
	unauthorized.Description = "The email or password is incorrect."
	unauthorized.Content[ProblemContentType].Example = signInProblem(account.ErrInvalidCredentials)

	forbidden := responses[strconv.Itoa(http.StatusForbidden)]
	forbidden.Description = "The password is right, but an administrator has deactivated the account."
	forbidden.Content[ProblemContentType].Example = accountDeactivatedProblem()

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent sign-in failures from this address."
	throttled.Content[ProblemContentType].Example = throttleProblem(session.ErrThrottled)

	return responses
}

// signInProblem maps expected credential and throttle failures to safe text.
func signInProblem(err error) error {
	if errors.Is(err, account.ErrInvalidCredentials) {
		return NewProblem(http.StatusUnauthorized, invalidCredentialsType, "Sign-in failed", "The email or password is incorrect.")
	}
	if errors.Is(err, account.ErrDeactivated) {
		return accountDeactivatedProblem()
	}
	if errors.Is(err, emailaddress.ErrInvalid) {
		return InvalidEmail("body.email")
	}

	return throttleProblem(err)
}

// ========================
// Code sign-in
// ========================

const (
	invalidChallengeType  = ProblemPrefix + "sign-in-challenge-invalid"
	invalidSignInCodeType = ProblemPrefix + "invalid-sign-in-code"
)

type newCodeSession struct {
	Code string `json:"code" writeOnly:"true" maxLength:"128" doc:"Authenticator code or unused backup code."`
}

type codeSessionInput struct {
	challenge string
	device    session.Device
	Body      newCodeSession
}

// Resolve reads the HttpOnly proof cookie without making it a client argument.
// The new session keeps this request's device details, not the password step's.
func (in *codeSessionInput) Resolve(ctx huma.Context) []error {
	cookie, err := huma.ReadCookie(ctx, challengeCookieName)
	if err == nil {
		in.challenge = cookie.Value
	}
	return resolveDevice(ctx, &in.device)
}

func registerCodeSignIn(api *API, handler sessionHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID:   "createSessionWithCode",
		Method:        http.MethodPost,
		Path:          sessionsPath + "/totp",
		Summary:       "Sign In with Code",
		Tags:          []string{tagSessions},
		Description:   "Completes a sign-in that needs a second factor, with an authenticator code or a backup code.",
		DefaultStatus: http.StatusCreated,
		Security:      []map[string][]string{{challengeSecuritySchemeName: {}}},
		Middlewares:   huma.Middlewares{WithNoStore},
		Responses:     codeSignInResponses(api),
	}, handler.handleCreateSessionWithCode)
}

func (h sessionHandler) handleCreateSessionWithCode(ctx context.Context, in *codeSessionInput) (*sessionOutput, error) {
	issued, err := h.codes.Complete(ctx, in.challenge, in.Body.Code, in.device)
	if err != nil {
		problem := codeSignInProblem(err)
		if errors.Is(err, session.ErrInvalidChallenge) || errors.Is(err, account.ErrDeactivated) {
			// Discard proof that can't complete, so the browser starts again
			// with a password.
			cleared := challengeCookie("", -1)
			return nil, huma.ErrorWithHeaders(problem, http.Header{"Set-Cookie": {cleared.String()}})
		}
		return nil, problem
	}

	// Replace password proof with the committed session.
	return &sessionOutput{
		SetCookie: []http.Cookie{
			SessionCookie(issued.Secret, int(issued.State.ExpiresAt.Sub(h.now())/time.Second)),
			challengeCookie("", -1),
		},
		Body: Data(signInResult{Step: session.SignInStepComplete}).Body,
	}, nil
}

func codeSignInResponses(api *API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusUnauthorized, http.StatusForbidden, http.StatusUnprocessableEntity, http.StatusTooManyRequests)

	unauthorized := responses[strconv.Itoa(http.StatusUnauthorized)]
	unauthorized.Description = "The challenge is missing, expired, consumed, or exhausted. Enter the password again."
	unauthorized.Content[ProblemContentType].Example = codeSignInProblem(session.ErrInvalidChallenge)

	forbidden := responses[strconv.Itoa(http.StatusForbidden)]
	forbidden.Description = "An administrator deactivated the account after the password step. The challenge is discarded."
	forbidden.Content[ProblemContentType].Example = codeSignInProblem(account.ErrDeactivated)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs or second-factor code are invalid."
	invalid.Content[ProblemContentType].Example = codeSignInProblem(totp.ErrInvalidCode)

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent failed code attempts for this account."
	throttled.Content[ProblemContentType].Example = totpThrottleProblem(totp.ErrThrottled)

	return responses
}

func codeSignInProblem(err error) error {
	switch {
	case errors.Is(err, account.ErrDeactivated):
		return accountDeactivatedProblem()
	case errors.Is(err, session.ErrInvalidChallenge):
		return NewProblem(
			http.StatusUnauthorized, invalidChallengeType,
			"Sign in again", "Enter your email and password to start sign-in again.",
		)
	case errors.Is(err, totp.ErrInvalidCode):
		return NewProblem(
			http.StatusUnprocessableEntity, invalidSignInCodeType,
			"Invalid sign-in code", "Enter a current authenticator code or an unused backup code.",
			InputError{
				Location: "body.code",
				Message:  "Enter a current authenticator code or an unused backup code.",
			},
		)
	default:
		return totpThrottleProblem(err)
	}
}

// ========================
// Current session
// ========================

// currentSession is the signed-in account, its TOTP enrollment requirement,
// and whether its email is verified.
type currentSession struct {
	Email         string       `json:"email"`
	Role          account.Role `json:"role" enum:"member,admin"`
	TOTPRequired  bool         `json:"totpRequired"`
	EmailVerified bool         `json:"emailVerified" doc:"Whether the account proved control of its email address with a verification link."`
}

// registerCurrentSession adds the signed-in account operation.
func registerCurrentSession(api *API, handler sessionHandler) {
	huma.Register(api.Enrollment(), huma.Operation{
		OperationID: "getCurrentSession",
		Method:      http.MethodGet,
		Path:        currentSessionPath,
		Summary:     "Get Current Session",
		Tags:        []string{tagSessions},
		Description: "Returns the signed-in account.",
	}, handler.handleGetCurrentSession)
}

// handleGetCurrentSession returns the identity checked by access middleware.
func (h sessionHandler) handleGetCurrentSession(ctx context.Context, _ *struct{}) (*Output[currentSession], error) {
	identity := currentFrom(ctx).Identity
	return Data(currentSession{
		Email: identity.User.Email, Role: identity.User.Role,
		TOTPRequired: identity.TOTPRequired, EmailVerified: identity.EmailVerified,
	}), nil
}

// ========================
// Sign-out
// ========================

// signOutOutput clears the browser cookie without a response body.
type signOutOutput struct {
	SetCookie http.Cookie `header:"Set-Cookie"`
}

// registerSignOut adds browser session deletion.
func registerSignOut(api *API, handler sessionHandler) {
	huma.Register(api.Enrollment(), huma.Operation{
		OperationID:   "deleteCurrentSession",
		Method:        http.MethodDelete,
		Path:          currentSessionPath,
		Summary:       "Sign Out",
		Tags:          []string{tagSessions},
		Description:   "Ends the current session.",
		DefaultStatus: http.StatusNoContent,
	}, handler.handleDeleteCurrentSession)
}

// handleDeleteCurrentSession deletes the checked session and clears its cookie.
func (h sessionHandler) handleDeleteCurrentSession(ctx context.Context, _ *struct{}) (*signOutOutput, error) {
	current := currentFrom(ctx)
	if err := h.service.SignOut(ctx, current.Session); err != nil {
		return nil, err
	}
	return &signOutOutput{SetCookie: SessionCookie("", -1)}, nil
}

// ========================
// Session list
// ========================

// listedSession is one of the user's live sessions. Browser and OS are empty
// when the User-Agent does not name them.
type listedSession struct {
	ID           uuid.UUID `json:"id" format:"uuid"`
	Browser      string    `json:"browser"`
	OS           string    `json:"os"`
	SignedInAt   time.Time `json:"signedInAt"`
	LastActiveAt time.Time `json:"lastActiveAt" doc:"Updated at most once an hour."`
	SignedInFrom string    `json:"signedInFrom" doc:"Client address at sign-in. Empty when unknown."`
	Current      bool      `json:"current" doc:"True for the session that made this request."`
}

type listedSessions struct {
	Sessions []listedSession `json:"sessions" nullable:"false" doc:"Live sessions, newest sign-in first."`
}

func registerSessionList(api *API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "listSessions",
		Method:      http.MethodGet,
		Path:        sessionsPath,
		Summary:     "List Sessions",
		Tags:        []string{tagSessions},
		Description: "Lists the signed-in account's live sessions.",
	}, handler.handleListSessions)
}

func (h sessionHandler) handleListSessions(ctx context.Context, _ *struct{}) (*Output[listedSessions], error) {
	current := currentFrom(ctx)
	sessions, err := h.service.List(ctx, current)
	if errors.Is(err, session.ErrUnauthenticated) {
		return nil, Unauthenticated()
	}
	if err != nil {
		return nil, err
	}
	listed := listedSessions{Sessions: make([]listedSession, 0, len(sessions))}
	for _, l := range sessions {
		item := listedSession{
			ID: l.ID, Browser: l.Browser, OS: l.OS,
			SignedInAt: l.CreatedAt, LastActiveAt: l.LastUsedAt, Current: l.Current,
		}
		if l.SignedInFrom.IsValid() {
			item.SignedInFrom = l.SignedInFrom.String()
		}
		listed.Sessions = append(listed.Sessions, item)
	}
	return Data(listed), nil
}

// ========================
// Session end
// ========================

const (
	sessionNotFoundType  = ProblemPrefix + "session-not-found"
	sessionIsCurrentType = ProblemPrefix + "session-is-current"
)

// endedSessions counts the sessions a request ended.
type endedSessions struct {
	Ended int `json:"ended" minimum:"0"`
}

type sessionEndInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Session ID from the session list."`
}

func registerSessionEnd(api *API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "deleteSession",
		Method:      http.MethodDelete,
		Path:        sessionsPath + "/{id}",
		Summary:     "End Session",
		Tags:        []string{tagSessions},
		Description: "Ends another session of the signed-in account. To end the current session, sign out instead.",
		Responses:   sessionEndResponses(api),
	}, handler.handleDeleteSession)
}

func (h sessionHandler) handleDeleteSession(ctx context.Context, in *sessionEndInput) (*Output[endedSessions], error) {
	current := currentFrom(ctx)
	if err := h.service.End(ctx, current, in.ID); err != nil {
		return nil, sessionEndProblem(err)
	}
	return Data(endedSessions{Ended: 1}), nil
}

func sessionEndResponses(api *API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict)

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The session has ended, expired, or is not one of this account's."
	notFound.Content[ProblemContentType].Example = sessionEndProblem(session.ErrNotFound)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The session is the one making this request. Sign out instead."
	conflict.Content[ProblemContentType].Example = sessionEndProblem(session.ErrCurrentSession)

	return responses
}

// sessionEndProblem maps the errors of ending one session.
func sessionEndProblem(err error) error {
	switch {
	case errors.Is(err, session.ErrUnauthenticated):
		return Unauthenticated()
	case errors.Is(err, session.ErrNotFound):
		return NewProblem(http.StatusNotFound, sessionNotFoundType, "Session not found", "The session has already ended or does not exist.")
	case errors.Is(err, session.ErrCurrentSession):
		return NewProblem(http.StatusConflict, sessionIsCurrentType, "Session is current", "Sign out to end this browser's session.")
	default:
		return err
	}
}

// ========================
// Other sessions end
// ========================

func registerOtherSessionsEnd(api *API, handler sessionHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "deleteOtherSessions",
		Method:      http.MethodDelete,
		Path:        otherSessionsPath,
		Summary:     "End Other Sessions",
		Tags:        []string{tagSessions},
		Description: "Ends every session of the signed-in account except the current one. The count excludes sessions that had already expired.",
	}, handler.handleDeleteOtherSessions)
}

func (h sessionHandler) handleDeleteOtherSessions(ctx context.Context, _ *struct{}) (*Output[endedSessions], error) {
	current := currentFrom(ctx)
	ended, err := h.service.EndOthers(ctx, current)
	if errors.Is(err, session.ErrUnauthenticated) {
		return nil, Unauthenticated()
	}
	if err != nil {
		return nil, err
	}
	return Data(endedSessions{Ended: ended}), nil
}
