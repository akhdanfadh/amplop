package mailapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/util/memberid"
)

const (
	connectedAccountsPath = "/connected-accounts"

	// googleCallbackPath is the address Google sends the member back to.
	// The setup guide tells administrators to register it, so it never
	// changes.
	googleCallbackPath = connectedAccountsPath + "/google/callback"

	// connectLandingPath is the web route the callback ends on, and
	// outcomeParam its one query parameter: the address carries only the
	// outcome.
	connectLandingPath = "/connected-accounts"
	outcomeParam       = "outcome"
)

// GoogleCallbackURL returns the address Google sends members back to for an
// amplop served at publicURL, which the Google client registers.
func GoogleCallbackURL(publicURL *url.URL) string {
	return publicURL.JoinPath(httpapi.Prefix, googleCallbackPath).String()
}

// syncService reports where accounts' synchronization stands and starts an
// account's sync when its member asks.
type syncService interface {
	Reports(ctx context.Context, accountIDs []int64) ([]mailsync.Report, error)
	Stopped(ctx context.Context) (bool, error)
	Request(ctx context.Context, userID memberid.ID, accountID int64) (mailsync.Report, error)
}

type connectedAccountHandler struct {
	accounts  *connectedaccount.Service
	providers offeredProviders
	syncs     syncService
	// lookup is the kit's [httpapi.API.Lookup], for the callback, which
	// checks its session itself.
	lookup func(ctx context.Context, secret string) (httpapi.Caller, bool, error)
	logger *slog.Logger
}

func registerConnectedAccounts(api *httpapi.API, logger *slog.Logger, accounts *connectedaccount.Service, providers offeredProviders, syncs syncService) {
	handler := connectedAccountHandler{accounts: accounts, providers: providers, syncs: syncs, lookup: api.Lookup, logger: logger}

	registerConnectedAccountList(api, handler)
	registerAccountSync(api, handler)
	registerAccountProviders(api, handler)
	registerGmailConnect(api, handler)
	registerAccountReconnect(api, handler)
	registerGoogleCallback(api, handler)
	registerAccountRename(api, handler)
	registerAccountDisconnect(api, handler)
}

const (
	gmailNotConfiguredType       = httpapi.ProblemPrefix + "gmail-not-configured"
	connectThrottledType         = httpapi.ProblemPrefix + "connect-throttled"
	connectedAccountNotFoundType = httpapi.ProblemPrefix + "connected-account-not-found"
)

// connectedAccount is one of the member's connected accounts. Google's ID
// for the account stays on the server.
type connectedAccount struct {
	ID                  int64                         `json:"id"`
	Provider            connectedaccount.ProviderName `json:"provider" enum:"gmail"`
	Email               string                        `json:"email"`
	NeedsReconnectSince *time.Time                    `json:"needsReconnectSince" nullable:"true" doc:"When Google stopped accepting the account's permission; null until it does. Reconnecting clears it."`
	Status              connectedaccount.Status       `json:"status" enum:"usable,needs-reconnect,token-unreadable" doc:"Whether amplop can use the account, as far as it knows now. usable: the saved permission opens and Google has not refused it, which it may still do at the next use. needs-reconnect: Google stopped accepting its permission, since needsReconnectSince. token-unreadable: no key amplop has opens the permission it saved, e.g. after a server key was lost; checked at each read, so restoring the key makes it usable again. Reconnecting fixes either."`
	CreatedAt           time.Time                     `json:"createdAt"`
	Name                *string                       `json:"name" nullable:"true" doc:"What the member calls the account, shown instead of its email; null until they choose one."`
	Color               int                           `json:"color" minimum:"1" maximum:"8" doc:"The account's colour, one of eight the web app defines, given at connect: the lowest the member's other accounts use least."`
}

func connectedAccountOf(account connectedaccount.Account) connectedAccount {
	return connectedAccount{
		ID:                  account.ID,
		Provider:            account.Provider,
		Email:               account.Email,
		NeedsReconnectSince: account.NeedsReconnectSince,
		Status:              account.Status,
		CreatedAt:           account.CreatedAt,
		Name:                accountName(account),
		Color:               account.Color,
	}
}

// accountName returns account's name, or nil when the member has chosen
// none.
func accountName(account connectedaccount.Account) *string {
	if account.Name == "" {
		return nil
	}
	return &account.Name
}

// connectedAccountInput names one of the caller's connected accounts in
// the path.
type connectedAccountInput struct {
	ID int64 `path:"id" minimum:"1" doc:"Connected account ID from the list."`
}

// connectedAccountProblem maps the errors every operation on one account
// shares.
func connectedAccountProblem(err error) error {
	switch {
	case errors.Is(err, connectedaccount.ErrNotFound):
		return httpapi.NewProblem(http.StatusNotFound, connectedAccountNotFoundType, "Account not found", "The connected account does not exist.")
	// The member was deactivated after the session was checked.
	case errors.Is(err, connectedaccount.ErrDeactivated):
		return httpapi.Unauthenticated()
	default:
		return err
	}
}

// accountNotFoundResponse documents a 404 for an account id in responses.
func accountNotFoundResponse(responses map[string]*huma.Response) {
	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The signed-in account has no connected account with this id."
	notFound.Content[httpapi.ProblemContentType].Example = connectedAccountProblem(connectedaccount.ErrNotFound)
}

// errGmailNotConfigured means no Google client is configured, which the
// operations of other features that reach Gmail answer before they save
// anything.
var errGmailNotConfigured = errors.New("gmail is not configured")

// offeredProviders says which providers an administrator set up a client
// for, which every operation that reaches a provider asks.
type offeredProviders struct {
	gmail bool
}

// offered reports whether accounts can be connected with provider, and its
// accounts reconnected, synced, and sent from.
func (p offeredProviders) offered(provider connectedaccount.ProviderName) bool {
	return provider == connectedaccount.ProviderGmail && p.gmail
}
