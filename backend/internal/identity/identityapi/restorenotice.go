package identityapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/restorenotice"
	"amplop/internal/infra/httpapi"
)

type restoreNoticeHandler struct {
	service *restorenotice.Service
}

// registerRestoreNotice adds the operation that dismisses the notice;
// getCurrentSession reads the notice.
func registerRestoreNotice(api *httpapi.API, service *restorenotice.Service) {
	handler := restoreNoticeHandler{service: service}
	registerDismissRestoreNotice(api, handler)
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
