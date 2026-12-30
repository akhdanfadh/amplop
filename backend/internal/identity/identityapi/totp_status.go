package identityapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
)

type totpStatus struct {
	Status             totp.State `json:"status" enum:"off,pending,expired,on" doc:"off: also while another session's enrollment is unfinished; pending: this session started an enrollment; expired: an unfinished enrollment, of any session, ran out of time."`
	BackupCodesLeft    int        `json:"backupCodesLeft" minimum:"0" maximum:"10"`
	BackupCodesWaiting bool       `json:"backupCodesWaiting" doc:"Whether new backup codes wait for Finish: during enrollment after the code check, or while replacing codes."`
	Offered            bool       `json:"offered" doc:"Whether amplop still offers this account two-factor setup: true while two-factor authentication is not on and the account has not asked to stop the offer."`
}

func registerGetTOTPStatus(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "getTOTPStatus",
		Method:      http.MethodGet,
		Path:        totpPath,
		Summary:     "Get Two-Factor Status",
		Tags:        []string{tagTwoFactor},
	}, handler.handleGetTOTPStatus)
}

func (h totpHandler) handleGetTOTPStatus(ctx context.Context, _ *struct{}) (*httpapi.Output[totpStatus], error) {
	current := currentFrom(ctx)
	status, err := h.service.Status(ctx, current.Identity.User.ID, current.Session.ID())
	if err != nil {
		return nil, err
	}
	return httpapi.Data(totpStatusOf(status)), nil
}

// totpStatusOf returns status as the API answers it.
func totpStatusOf(status totp.Status) totpStatus {
	return totpStatus{Status: status.State, BackupCodesLeft: status.BackupCodesLeft, BackupCodesWaiting: status.BackupCodesWaiting, Offered: status.Offered}
}
