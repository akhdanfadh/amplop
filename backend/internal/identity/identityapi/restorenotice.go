package identityapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/restorenotice"
	"amplop/internal/identity/systememail"
	"amplop/internal/infra/httpapi"
)

type restoreNoticeHandler struct {
	service *restorenotice.Service
}

// restoreEmailsPath is where the emails about the last restore are listed and
// sent.
const restoreEmailsPath = "/restore-notice/emails"

// registerRestoreNotice adds the operations that dismiss the notice, and list
// and send the emails about it; getCurrentSession reads the notice.
func registerRestoreNotice(api *httpapi.API, service *restorenotice.Service) {
	handler := restoreNoticeHandler{service: service}
	registerDismissRestoreNotice(api, handler)
	registerListRestoreEmails(api, handler)
	registerSendRestoreEmails(api, handler)
}

func registerDismissRestoreNotice(api *httpapi.API, handler restoreNoticeHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID:   "dismissRestoreNotice",
		Method:        http.MethodPost,
		Path:          "/restore-notice/dismiss",
		Summary:       "Dismiss Restore Notice",
		Tags:          []string{tagRestoreNotice},
		Description:   "Marks the signed-in account's notice of a restore dismissed, so clients stop showing it on every page. The notice stays readable, and an email about the restore that has not gone out still goes. A later restore brings a new notice. Dismissing again changes nothing.",
		DefaultStatus: http.StatusNoContent,
		Extensions:    httpapi.Idempotent(),
	}, handler.handleDismissRestoreNotice)
}

func (h restoreNoticeHandler) handleDismissRestoreNotice(ctx context.Context, _ *struct{}) (*struct{}, error) {
	return nil, h.service.Dismiss(ctx, currentFrom(ctx).Identity.User.ID)
}

// restoreEmails is whose email about the last restore is not sent.
type restoreEmails struct {
	Waiting []string `json:"waiting" nullable:"false" doc:"The addresses of the active accounts whose email is on its way. One that can't go is tried again for a while, then becomes unsent."`
	Unsent  []string `json:"unsent" nullable:"false" doc:"The addresses of the active accounts that were not emailed, with no email on its way. Until the maintenance a restore started has ended, administrators alone: its end emails the members."`
	// Listed here, so every client offers only what the service accepts
	// instead of restating its rule (AGENTS.md, "API contract").
	AllowedActions []restorenotice.Action `json:"allowedActions" nullable:"false" doc:"What an administrator can ask of these emails now: send (Send Restore Emails), which is missing until the system email settings in use pass a test. Empty too when there is no restore to tell of any more. A listed action can still be refused when the settings changed since this read. Clients ignore values they don't know."`
}

// TransformSchema lists allowedActions' values from [restorenotice.Actions].
func (restoreEmails) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	actions := restorenotice.Actions()
	values := make([]any, 0, len(actions))
	for _, action := range actions {
		values = append(values, string(action))
	}
	s.Properties["allowedActions"].Items.Enum = values
	return s
}

func registerListRestoreEmails(api *httpapi.API, handler restoreNoticeHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID: "listRestoreEmails",
		Method:      http.MethodGet,
		Path:        restoreEmailsPath,
		Summary:     "List Unsent Restore Emails",
		Tags:        []string{tagRestoreNotice},
		Description: "Returns whose email about the last restore is not sent. Both lists are empty when everyone was emailed, when the database was never restored, and once the restore is too long ago for the news to help.",
	}, handler.handleListRestoreEmails)
}

func (h restoreNoticeHandler) handleListRestoreEmails(ctx context.Context, _ *struct{}) (*httpapi.Output[restoreEmails], error) {
	emails, err := h.service.Emails(ctx)
	if err != nil {
		return nil, err
	}
	// Empty, not nil: the contract promises lists, never null.
	return httpapi.Data(restoreEmails{
		Waiting:        append([]string{}, emails.Waiting...),
		Unsent:         append([]string{}, emails.Unsent...),
		AllowedActions: append([]restorenotice.Action{}, emails.AllowedActions...),
	}), nil
}

func registerSendRestoreEmails(api *httpapi.API, handler restoreNoticeHandler) {
	huma.Register(api.Admin(), huma.Operation{
		OperationID:   "sendRestoreEmails",
		Method:        http.MethodPost,
		Path:          restoreEmailsPath,
		Summary:       "Send Restore Emails",
		Tags:          []string{tagRestoreNotice},
		Description:   "Emails, in the background, each account List Unsent Restore Emails lists as unsent. Repeated, it emails nobody whose email is on its way or sent.",
		DefaultStatus: http.StatusNoContent,
		Extensions:    httpapi.Idempotent(),
		Responses:     sendRestoreEmailsResponses(api),
	}, handler.handleSendRestoreEmails)
}

func (h restoreNoticeHandler) handleSendRestoreEmails(ctx context.Context, _ *struct{}) (*struct{}, error) {
	return nil, sendRestoreEmailsProblem(h.service.SendUnsent(ctx))
}

func sendRestoreEmailsResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict)

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The system email settings in use have not passed a test."
	conflict.Content[httpapi.ProblemContentType].Example = sendRestoreEmailsProblem(systememail.ErrNotTested)
	return responses
}

func sendRestoreEmailsProblem(err error) error {
	if errors.Is(err, systememail.ErrNotTested) || errors.Is(err, systememail.ErrNotConfigured) {
		return httpapi.NewProblem(http.StatusConflict, systemEmailNotTestedType, "System email not tested",
			"Save the system email settings and send a test message that passes before emailing anyone about the restore.")
	}
	return err
}
