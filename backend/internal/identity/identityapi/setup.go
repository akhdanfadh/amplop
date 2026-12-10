package identityapi

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/session"
	"amplop/internal/identity/setup"
	"amplop/internal/infra/httpapi"
	"amplop/internal/util/emailaddress"
)

const setupPath = "/setup"

// setupService reports whether the first administrator can be created,
// and creates it.
type setupService interface {
	Status(ctx context.Context) (setup.Status, error)
	Setup(ctx context.Context, input setup.Input) (account.User, error)
}

// firstAdminSignIn signs in the administrator setup just created.
type firstAdminSignIn interface {
	SignInFirstAdmin(ctx context.Context, userID int64, device session.Device) (session.SignedIn, error)
}

// setupHandler holds the dependencies shared by setup HTTP handlers.
type setupHandler struct {
	service  setupService
	throttle setupThrottle
	signIn   firstAdminSignIn
	now      func() time.Time // counts the session cookie's lifetime
}

func registerSetup(api *httpapi.API, service setupService, throttle setupThrottle, signIn firstAdminSignIn, now func() time.Time) {
	handler := setupHandler{service: service, throttle: throttle, signIn: signIn, now: now}
	registerSetupStatus(api, handler)
	registerFirstAdmin(api, handler)
}

// ========================
// Setup status
// ========================

type setupStatus struct {
	Status setup.Status `json:"status" enum:"unconfigured,open,done"`
}

// registerSetupStatus adds the public setup-state operation.
func registerSetupStatus(api *httpapi.API, handler setupHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "getSetupStatus",
		Method:      http.MethodGet,
		Path:        setupPath,
		Summary:     "Get Setup Status",
		Tags:        []string{tagSetup},
		Description: "Whether the first administrator can be created: done once an administrator exists, and done stays done; otherwise unconfigured without a setup token, or open with one.",
	}, handler.handleGetSetupStatus)
}

// handleGetSetupStatus reports the first-admin setup state.
func (h setupHandler) handleGetSetupStatus(ctx context.Context, _ *struct{}) (*httpapi.Output[setupStatus], error) {
	status, err := h.service.Status(ctx)
	if err != nil {
		return nil, err
	}
	return httpapi.Data(setupStatus{Status: status}), nil
}

// ========================
// First administrator
// ========================

const (
	setupDoneType         = httpapi.ProblemPrefix + "setup-done"
	setupUnconfiguredType = httpapi.ProblemPrefix + "setup-unconfigured"
	setupTokenInvalidType = httpapi.ProblemPrefix + "setup-token-invalid"
)

// setupThrottle reserves setup failures against the shared address limit.
type setupThrottle interface {
	BeginSetup(ctx context.Context, addr netip.Addr) (int64, error)
	Succeed(ctx context.Context, id int64) error
}

// newSetup is the request body. Huma checks its fields before calling Setup.
type newSetup struct {
	Token    httpapi.SecretText `json:"token" writeOnly:"true"`
	Email    string             `json:"email" format:"idn-email" minLength:"3" maxLength:"254" doc:"Letters A to Z are saved in lowercase."`
	Password httpapi.SecretText `json:"password" writeOnly:"true" minLength:"15" maxLength:"128"`
}

// setupInput combines setup fields with the requesting browser's details.
type setupInput struct {
	Body   newSetup
	device session.Device
}

// Resolve reads the device details: the User-Agent and the client address
// Gin's proxy rules select, used for throttling and kept by the new session.
// Huma calls it automatically after parsing the request, before the handler.
func (in *setupInput) Resolve(ctx huma.Context) []error {
	return resolveDevice(ctx, &in.device)
}

// firstAdminOutput carries the new administrator and its session cookie.
type firstAdminOutput struct {
	SetCookie []http.Cookie `header:"Set-Cookie"`
	Body      httpapi.Response[firstAdmin]
}

type firstAdmin struct {
	ID    int64  `json:"id"`
	Email string `json:"email"`
}

// registerFirstAdmin adds the first-administrator operation.
func registerFirstAdmin(api *httpapi.API, handler setupHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID:   "createFirstAdmin",
		Method:        http.MethodPost,
		Path:          setupPath,
		Summary:       "Create First Administrator",
		Tags:          []string{tagSetup},
		Description:   "Creates the first administrator with the setup token and signs them in with a 15-minute session that can only set up two-factor authentication. Works once, and only while a setup token is configured.",
		DefaultStatus: http.StatusCreated,
		Responses:     firstAdminResponses(api),
	}, handler.handleCreateFirstAdmin)
}

// handleCreateFirstAdmin creates the first administrator and signs them in.
func (h setupHandler) handleCreateFirstAdmin(ctx context.Context, in *setupInput) (*firstAdminOutput, error) {
	// 1. Reserve a throttle attempt before claiming setup.
	id, err := h.throttle.BeginSetup(ctx, in.device.Addr)
	if err != nil {
		return nil, throttleProblem(err)
	}

	// 2. Claim setup. A failure keeps the attempt, so it counts.
	user, err := h.service.Setup(ctx, setup.Input{
		Token:    in.Body.Token.Text,
		Email:    in.Body.Email,
		Password: in.Body.Password.Text,
	})
	if err != nil {
		return nil, firstAdminProblem(err)
	}
	if err := h.throttle.Succeed(ctx, id); err != nil {
		return nil, err
	}

	// 3. Sign the administrator in, only once they exist. If this fails,
	// they sign in as usual.
	signedIn, err := h.signIn.SignInFirstAdmin(ctx, user.ID.Int64(), in.device)
	if err != nil {
		return nil, err
	}
	maxAge := int(signedIn.ExpiresAt.Sub(h.now()) / time.Second)
	return &firstAdminOutput{
		SetCookie: []http.Cookie{httpapi.SessionCookie(signedIn.Secret, maxAge), challengeCookie("", -1)},
		Body:      httpapi.Data(firstAdmin{ID: user.ID.Int64(), Email: user.Email}).Body,
	}, nil
}

// firstAdminResponses documents the operation's expected failures.
func firstAdminResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusForbidden, http.StatusConflict, http.StatusTooManyRequests)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "Setup is complete or no setup token is configured."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"setupDone":         {Value: firstAdminProblem(setup.ErrDone)},
		"setupUnconfigured": {Value: firstAdminProblem(setup.ErrUnconfigured)},
	}

	forbidden := responses[strconv.Itoa(http.StatusForbidden)]
	forbidden.Description = "The setup token is invalid."
	forbidden.Content[httpapi.ProblemContentType].Example = firstAdminProblem(setup.ErrTokenInvalid)

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many recent failed attempts from this address."
	throttled.Content[httpapi.ProblemContentType].Example = throttleProblem(session.ErrThrottled)

	return responses
}

func firstAdminProblem(err error) error {
	switch {
	case errors.Is(err, setup.ErrDone):
		return httpapi.NewProblem(http.StatusConflict, setupDoneType, "Setup complete", "An administrator has already been created.")
	case errors.Is(err, setup.ErrUnconfigured):
		return httpapi.NewProblem(http.StatusConflict, setupUnconfiguredType, "Setup unavailable", "Configure AMPLOP_SETUP_TOKEN to enable setup.")
	case errors.Is(err, setup.ErrTokenInvalid):
		return httpapi.NewProblem(http.StatusForbidden, setupTokenInvalidType, "Setup token invalid", "The setup token is invalid.")
	case errors.Is(err, emailaddress.ErrInvalid):
		return httpapi.InvalidEmail("body.email")
	default:
		return err
	}
}
