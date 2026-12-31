package mailapi

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"net/http"
	"net/url"
	"strconv"

	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider"
	"amplop/internal/util/duration"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// authorization is where the browser goes next: Google's consent page.
type authorization struct {
	URL string `json:"url" format:"uri"`
}

// TransformSchema describes url with [connectedaccount.StateLifetime].
func (authorization) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["url"].Description = fmt.Sprintf(
		"Google's consent page. Open it in the same browser tab; Google then sends the browser back to amplop, which ends on the web app's /connected-accounts page with an outcome. The address works once, for %s, and only for this session.",
		duration.Words(connectedaccount.StateLifetime))
	return s
}

func registerConnectGmail(api *httpapi.API, handler connectedAccountHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "connectGmail",
		Method:      http.MethodPost,
		Path:        connectedAccountsPath + "/google",
		Summary:     "Connect Gmail",
		Tags:        []string{tagConnectedAccounts},
		Description: "Starts connecting a Gmail account: returns the address of Google's consent page. " +
			fmt.Sprintf("At most %d connections or reconnections may be unfinished at once; each counts for %s unless finished.",
				connectedaccount.MaxUnfinishedStarts, duration.Words(connectedaccount.StateLifetime)),
		Responses: connectStartResponses(api),
	}, handler.handleConnectGmail)
}

func (h connectedAccountHandler) handleConnectGmail(ctx context.Context, _ *struct{}) (*httpapi.Output[authorization], error) {
	return h.start(ctx, 0)
}

// start begins the flow for the signed-in account; accountID is the
// account to reconnect, or 0 for a new one.
func (h connectedAccountHandler) start(ctx context.Context, accountID int64) (*httpapi.Output[authorization], error) {
	// Start refuses without a Google client before it looks the account up,
	// so a reconnect of an account that does not exist answers 409 too.
	caller := httpapi.CallerFrom(ctx)
	consentURL, err := h.accounts.Start(ctx, caller.MemberID, caller.SessionID, accountID)
	if err != nil {
		return nil, connectStartProblem(err)
	}
	return httpapi.Data(authorization{URL: consentURL}), nil
}

func connectStartResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusTooManyRequests)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No Google client is configured, so Gmail is not offered."
	conflict.Content[httpapi.ProblemContentType].Example = connectStartProblem(provider.ErrNotConfigured)

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many connections are unfinished."
	throttled.Content[httpapi.ProblemContentType].Example = connectStartProblem(connectedaccount.ErrStartThrottled)
	return responses
}

func connectStartProblem(err error) error {
	switch {
	case errors.Is(err, provider.ErrNotConfigured):
		return httpapi.NewProblem(http.StatusConflict, gmailNotConfiguredType, "Gmail not configured", "Gmail can't be connected until an administrator sets up a Google client.")
	case errors.Is(err, connectedaccount.ErrStartThrottled):
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, connectThrottledType, "Too many connections", "Too many Gmail connections were started recently."), err)
	// The session ended after it was checked.
	case errors.Is(err, connectedaccount.ErrSessionEnded):
		return httpapi.Unauthenticated()
	default:
		return connectedAccountProblem(err)
	}
}

func registerReconnectConnectedAccount(api *httpapi.API, handler connectedAccountHandler) {
	responses := connectStartResponses(api)
	maps.Copy(responses, api.ProblemResponses(http.StatusNotFound))
	accountNotFoundResponse(responses)

	huma.Register(api.Member(), huma.Operation{
		OperationID: "reconnectConnectedAccount",
		Method:      http.MethodPost,
		Path:        connectedAccountsPath + "/{id}/reconnect",
		Summary:     "Reconnect Account",
		Tags:        []string{tagConnectedAccounts},
		Description: "Starts reconnecting a connected account, e.g. one that needs reconnecting: returns the address of Google's consent page. " +
			"The member must choose the same Google account there. Limits as for connecting.",
		Responses: responses,
	}, handler.handleReconnectConnectedAccount)
}

func (h connectedAccountHandler) handleReconnectConnectedAccount(ctx context.Context, in *connectedAccountInput) (*httpapi.Output[authorization], error) {
	return h.start(ctx, in.ID)
}

// connectOutcome is how a connect flow ended, as the landing route's
// outcome parameter says.
type connectOutcome string

const (
	outcomeConnected        connectOutcome = "connected"
	outcomeCancelled        connectOutcome = "cancelled"
	outcomeGmailNotGranted  connectOutcome = "gmail-not-granted"
	outcomeEmailNotVerified connectOutcome = "email-not-verified"
	outcomeNoGmail          connectOutcome = "no-gmail"
	outcomeAlreadyConnected connectOutcome = "already-connected"
	outcomeDifferentAccount connectOutcome = "different-account"
	outcomeExpired          connectOutcome = "expired"
	outcomeFailed           connectOutcome = "failed"
)

// connectOutcomes lists every outcome, for the contract.
var connectOutcomes = []connectOutcome{
	outcomeConnected, outcomeCancelled, outcomeGmailNotGranted,
	outcomeEmailNotVerified, outcomeNoGmail, outcomeAlreadyConnected, outcomeDifferentAccount,
	outcomeExpired, outcomeFailed,
}

// googleCallbackInput is Google's redirect: the state, and either a code or
// an error, each a string without limits.
type googleCallbackInput struct {
	State string `query:"state" doc:"The state amplop sent to Google."`
	Code  string `query:"code" doc:"The authorization code, when the member agreed."`
	Error string `query:"error" doc:"Google's error, e.g. access_denied when the member cancelled."`

	// secret is the session cookie's value; zero when there is none.
	secret sensitive.Text
}

// Resolve reads the session cookie: the operation checks the session itself,
// so a refused one still ends on the landing route.
func (in *googleCallbackInput) Resolve(ctx huma.Context) []error {
	in.secret = httpapi.SessionSecret(ctx)
	return nil
}

// landing is the redirect to the landing route.
type landing struct {
	Location string `header:"Location" doc:"The web app's /connected-accounts page with an outcome parameter."`
}

func registerFinishGoogleConnect(api *httpapi.API, handler connectedAccountHandler) {
	huma.Register(api.Public(), huma.Operation{
		OperationID: "finishGoogleConnect",
		Method:      http.MethodGet,
		Path:        googleCallbackPath,
		Summary:     "Finish Gmail Connection",
		Tags:        []string{httpapi.TagRedirects},
		Description: "Google sends the browser here after its consent page; clients never call it. " +
			"It saves the connected account and redirects to the web app's /connected-accounts page, whose outcome parameter is a " +
			connectOutcomeSchemaName + ". Every outcome of the connection redirects there, also when amplop failed; a request that is not a page load gets a problem instead. " +
			"The outcome is expired when the state is unknown, used, or too old, or the session is missing, ended, or kept out by maintenance. A copy that is not ready answers the page load with a page that loads the address again once it is ready. The state works once.",
		// Public to the access check: a refused session must still end on
		// the landing route, not on a Problem Details body. The handler
		// checks the session, and the state is bound to it.
		Security:      []map[string][]string{{httpapi.SessionScheme: {}}},
		DefaultStatus: http.StatusSeeOther,
		// No parameter is refused: a refusal would show the member a
		// problem body where the landing route should open.
		SkipValidateParams: true,
		// The landing route reads the outcome from its address, which no
		// response body carries. The reference names the outcomes' schema
		// and keeps it in the contract, which drops schemas nothing
		// references, for the web to type them.
		Extensions: map[string]any{"x-landing-outcome": map[string]any{"$ref": "#/components/schemas/" + connectOutcomeSchemaName}},
	}, handler.handleFinishGoogleConnect)

	enum := make([]any, len(connectOutcomes))
	for i, outcome := range connectOutcomes {
		enum[i] = string(outcome)
	}
	api.AddSchema(connectOutcomeSchemaName, &huma.Schema{
		Type: huma.TypeString,
		Description: "How a Gmail connection ended, as the outcome parameter of the web app's /connected-accounts page says. " +
			"expired: the attempt can't be finished, e.g. it ran out of time, was already used, or maintenance started meanwhile.",
		Enum: enum,
	})
}

// connectOutcomeSchemaName names the contract's list of connect outcomes.
const connectOutcomeSchemaName = "ConnectOutcome"

func (h connectedAccountHandler) handleFinishGoogleConnect(ctx context.Context, in *googleCallbackInput) (*landing, error) {
	outcome, err := h.finish(ctx, in)
	if err != nil {
		level, logged := connectFailureLevel(ctx, err)
		if !logged {
			return nil, err
		}
		h.logger.Log(ctx, level, "gmail connect failed", "err", err)
	}
	// A relative reference: the browser resolves it against amplop's own
	// address, whatever the request's Host header says.
	location := connectLandingPath + "?" + url.Values{outcomeParam: {string(outcome)}}.Encode()
	return &landing{Location: location}, nil
}

// finish ends the flow in's state started and returns its outcome, with the
// error behind an [outcomeFailed] to log, which holds no code, state, or
// query string. The error is nil when nothing failed, e.g. without a Google
// client.
func (h connectedAccountHandler) finish(ctx context.Context, in *googleCallbackInput) (connectOutcome, error) {
	// Without a Google client the flow never runs, so the state is not
	// used: it still expires in minutes, bound to its session and PKCE
	// verifier. Asked before the session, and no failure to log.
	if !h.accounts.Offers(provider.Gmail) {
		return outcomeFailed, nil
	}

	// 1. Identify the session. Without one, while maintenance keeps it out,
	// or when the check fails, the state is still taken below, so it cannot
	// be used again; it then fails the session check.
	var userID memberid.ID
	var sessionID uuid.UUID
	var sessionErr error
	if !in.secret.IsZero() {
		caller, found, err := h.lookup(ctx, in.secret)
		switch {
		case found:
			userID, sessionID = caller.MemberID, caller.SessionID
		case err != nil:
			// The check failed; the state is still taken below.
			sessionErr = err
		}
	}

	// 2. Finish the flow. A reconnect ends as connected too.
	callback := connectedaccount.Callback{State: sensitive.NewText(in.State), Code: sensitive.NewText(in.Code), Error: in.Error}
	_, err := h.accounts.Finish(ctx, userID, sessionID, callback)
	if sessionErr != nil {
		return outcomeFailed, sessionErr
	}
	if err == nil {
		return outcomeConnected, nil
	}
	if outcome := callbackOutcome(err); outcome != outcomeFailed {
		return outcome, nil
	}
	return outcomeFailed, err
}

// connectFailureLevel returns the level to log err at, a failure that ended
// a connection as [outcomeFailed]: the one the same failure has in another
// request, whose status says it, where this one always redirects. It returns
// false for an error to return instead: one of amplop's own side after the
// client left, when no one follows the redirect. The kit then tells the
// client's leaving alone from a failure it must log.
func connectFailureLevel(ctx context.Context, err error) (slog.Level, bool) {
	switch {
	// The member disconnected the account while reconnecting it.
	case errors.Is(err, connectedaccount.ErrNotFound):
		return slog.LevelInfo, true
	case errors.Is(err, connectedaccount.ErrGrantFailed),
		errors.Is(err, context.DeadlineExceeded) && errors.Is(ctx.Err(), context.DeadlineExceeded):
		return slog.LevelWarn, true
	default:
		return slog.LevelError, !errors.Is(ctx.Err(), context.Canceled)
	}
}

// callbackOutcome returns the outcome of a flow [connectedaccount.Service.Finish]
// ended with err.
func callbackOutcome(err error) connectOutcome {
	switch {
	case errors.Is(err, connectedaccount.ErrStateInvalid):
		return outcomeExpired
	case errors.Is(err, connectedaccount.ErrCancelled):
		return outcomeCancelled
	case errors.Is(err, connectedaccount.ErrGmailNotGranted):
		return outcomeGmailNotGranted
	case errors.Is(err, connectedaccount.ErrEmailNotVerified):
		return outcomeEmailNotVerified
	case errors.Is(err, connectedaccount.ErrNoGmail):
		return outcomeNoGmail
	case errors.Is(err, connectedaccount.ErrAlreadyConnected):
		return outcomeAlreadyConnected
	case errors.Is(err, connectedaccount.ErrDifferentAccount):
		return outcomeDifferentAccount
	default:
		return outcomeFailed
	}
}
