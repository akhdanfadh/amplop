package identityapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
)

type totpStatus struct {
	Status             totp.State `json:"status" enum:"off,pending,expired,on" doc:"pending: enrollment started; expired: an unfinished enrollment ran out of time."`
	BackupCodesLeft    int        `json:"backupCodesLeft" minimum:"0" maximum:"10"`
	BackupCodesWaiting bool       `json:"backupCodesWaiting" doc:"Whether new backup codes wait for Finish: during enrollment after the code check, or while replacing codes."`
}

func registerTOTPStatus(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Enrollment(), huma.Operation{
		OperationID: "getTOTPStatus",
		Method:      http.MethodGet,
		Path:        totpPath,
		Summary:     "Get Two-Factor Status",
		Tags:        []string{tagTwoFactor},
	}, handler.handleGetTOTPStatus)
}

func (h totpHandler) handleGetTOTPStatus(ctx context.Context, _ *struct{}) (*httpapi.Output[totpStatus], error) {
	user := currentFrom(ctx).Identity.User
	status, err := h.service.Status(ctx, user.ID.Int64())
	if err != nil {
		return nil, err
	}
	return httpapi.Data(totpStatus{Status: status.State, BackupCodesLeft: status.BackupCodesLeft, BackupCodesWaiting: status.BackupCodesWaiting}), nil
}
