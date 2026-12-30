package identityapi

import (
	"context"
	"errors"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/infra/httpapi"
)

func registerStopTOTPOffer(api *httpapi.API, handler totpHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID:   "stopTOTPOffer",
		Method:        http.MethodPost,
		Path:          totpPath + "/offer/stop",
		Summary:       "Stop Two-Factor Offer",
		Tags:          []string{tagTwoFactor},
		Description:   "Saves that amplop should not offer this account two-factor setup again. Setting it up stays possible. Turning two-factor authentication off, a password reset, or an administrator recovery starts the offer again.",
		DefaultStatus: http.StatusOK,
		Extensions:    httpapi.Idempotent(),
	}, handler.handleStopTOTPOffer)
}

func (h totpHandler) handleStopTOTPOffer(ctx context.Context, _ *struct{}) (*httpapi.Output[totpStatus], error) {
	current := currentFrom(ctx)
	status, err := h.service.StopOffer(ctx, current.Identity.User.ID, current.Session.ID())
	if err != nil {
		return nil, stopTOTPOfferProblem(err)
	}
	return httpapi.Data(totpStatusOf(status)), nil
}

func stopTOTPOfferProblem(err error) error {
	// The account was deactivated, or the session ended, after it was checked.
	if errors.Is(err, account.ErrUserNotFound) || errors.Is(err, totp.ErrSessionEnded) {
		return httpapi.Unauthenticated()
	}
	return err
}
