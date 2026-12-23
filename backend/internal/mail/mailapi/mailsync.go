package mailapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"time"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider"
	"amplop/internal/util/duration"
)

const (
	accountNeedsReconnectType = httpapi.ProblemPrefix + "account-needs-reconnect"
	syncThrottledType         = httpapi.ProblemPrefix + "sync-throttled"
)

// accountSync is where a connected account's sync stands, as raw fields the
// web words.
type accountSync struct {
	Status        mailsync.Status `json:"status" enum:"waiting,running,complete,failed"`
	MessagesSoFar *int            `json:"messagesSoFar" nullable:"true" doc:"How many messages the running full sync has copied; null unless status is running. Gmail gives no total."`
	LastSyncedAt  *time.Time      `json:"lastSyncedAt" nullable:"true" doc:"When amplop last confirmed its copy matched Gmail: a sync finished, or the every-minute check found nothing new; null before the first."`
	Failure       *string         `json:"failure" nullable:"true" enum:"provider,token-unreadable,internal" doc:"Why the last sync, full or poll, failed; null once one succeeds. provider: Gmail kept failing, and amplop tries again. token-unreadable: the saved permission can no longer be read. internal: amplop failed. A complete account keeps a failed poll's."`
	FailedAt      *time.Time      `json:"failedAt" nullable:"true" doc:"When failure happened; null exactly when it is."`
}

// TransformSchema adds null to failure's values: Huma lists only the enum
// tag's, so a validator would refuse a healthy account's null. It
// describes status with [mailsync.Window] and [mailsync.FailedRetryAfter].
func (accountSync) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	if failure := s.Properties["failure"]; failure != nil && !slices.Contains(failure.Enum, nil) {
		failure.Enum = append(failure.Enum, nil)
	}
	s.Properties["status"].Description = fmt.Sprintf(
		"waiting: the first full sync, or the next after a reconnect, has not started. running: a full sync copies the last %s; new mail still arrives. complete: the copy is current, and kept so every minute. failed: the last full sync failed; amplop tries again %s later.",
		duration.Words(mailsync.Window), duration.Words(mailsync.FailedRetryAfter))
	return s
}

// accountSyncOf converts a report to its response.
func accountSyncOf(report mailsync.Report) accountSync {
	sync := accountSync{
		Status:       report.Status,
		LastSyncedAt: report.LastSyncedAt,
		FailedAt:     report.FailedAt,
	}
	if report.Status == mailsync.StatusRunning {
		sync.MessagesSoFar = &report.MessagesSoFar
	}
	if report.Failure != "" {
		failure := string(report.Failure)
		sync.Failure = &failure
	}
	return sync
}

func registerSyncConnectedAccount(api *httpapi.API, handler connectedAccountHandler) {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict, http.StatusTooManyRequests)
	accountNotFoundResponse(responses)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "Google stopped accepting the account's permission, so reconnect it first; or no Google client is configured, so Gmail is not offered."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"needsReconnect":     {Value: syncConnectedAccountProblem(connectedaccount.ErrNeedsReconnect)},
		"gmailNotConfigured": {Value: syncConnectedAccountProblem(provider.ErrNotConfigured)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = fmt.Sprintf("The account's sync was requested in the last %s.", duration.Words(mailsync.RequestWindow))
	throttled.Content[httpapi.ProblemContentType].Example = syncConnectedAccountProblem(mailsync.ErrRequestThrottled)

	huma.Register(api.Member(), huma.Operation{
		OperationID: "syncConnectedAccount",
		Method:      http.MethodPost,
		Path:        connectedAccountsPath + "/{id}/sync",
		Summary:     "Sync Account Now",
		Tags:        []string{tagConnectedAccounts},
		Description: "Starts a connected account's sync now instead of at the next minute: a check for new mail, or a full sync when one is due. " +
			"A sync already waiting or running keeps its place, with the same answer; it checks for mail again before it ends, or the next minute's check does. " +
			fmt.Sprintf("One request per account every %s. ", duration.Words(mailsync.RequestWindow)) +
			"The account's allowedActions in the list says whether it can sync now.",
		DefaultStatus: http.StatusAccepted,
		Responses:     responses,
	}, handler.handleSyncConnectedAccount)
}

func (h connectedAccountHandler) handleSyncConnectedAccount(ctx context.Context, in *connectedAccountInput) (*httpapi.Output[accountSync], error) {
	report, err := h.syncs.Request(ctx, httpapi.CallerFrom(ctx).MemberID, in.ID)
	if err != nil {
		return nil, syncConnectedAccountProblem(err)
	}
	return httpapi.Data(accountSyncOf(report)), nil
}

func syncConnectedAccountProblem(err error) error {
	switch {
	case errors.Is(err, mailsync.ErrNotFound):
		return connectedAccountProblem(connectedaccount.ErrNotFound)
	case errors.Is(err, provider.ErrNotConfigured):
		return httpapi.NewProblem(http.StatusConflict, gmailNotConfiguredType, "Gmail not configured", "Gmail accounts can't sync until an administrator sets up a Google client.")
	case errors.Is(err, connectedaccount.ErrNeedsReconnect):
		return httpapi.NewProblem(http.StatusConflict, accountNeedsReconnectType, "Account needs reconnecting", "Google stopped accepting this account's permission. Reconnect it to sync.")
	case errors.Is(err, mailsync.ErrRequestThrottled):
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, syncThrottledType, "Sync requested recently", "This account's sync was requested moments ago."), err)
	default:
		return connectedAccountProblem(err)
	}
}
