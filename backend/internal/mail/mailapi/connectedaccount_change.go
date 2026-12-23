package mailapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
)

type accountRenameInput struct {
	ID   int64 `path:"id" minimum:"1" doc:"Connected account ID from the list."`
	Body accountRenameInputBody
}

// accountRenameInputBody is the rename's body.
//
// DESIGN: Its name keeps the schema's, AccountRenameInputBody, which Huma
// gives an unnamed body after its field
// (https://pkg.go.dev/github.com/danielgtaylor/huma/v2#DefaultSchemaNamer).
type accountRenameInputBody struct {
	Name string `json:"name"`
}

// TransformSchema limits and describes name with
// [connectedaccount.MaxNameLength].
func (accountRenameInputBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	name := s.Properties["name"]
	maxLength := connectedaccount.MaxNameLength
	name.MaxLength = &maxLength
	name.Description = fmt.Sprintf(
		"The account's new name, at most %d characters as sent. The white space around it is dropped; empty, or only white space, clears it.",
		connectedaccount.MaxNameLength)
	return s
}

type renamedAccount struct {
	Account connectedAccount `json:"account"`
}

func registerRenameConnectedAccount(api *httpapi.API, handler connectedAccountHandler) {
	responses := api.ProblemResponses(http.StatusNotFound)
	accountNotFoundResponse(responses)

	huma.Register(api.Member(), huma.Operation{
		OperationID: "renameConnectedAccount",
		Method:      http.MethodPatch,
		Path:        connectedAccountsPath + "/{id}",
		Summary:     "Rename Account",
		Tags:        []string{tagConnectedAccounts},
		Description: "Sets the name the web app shows for a connected account instead of its email, or clears it. Only amplop keeps the name; Google's account is unchanged.",
		Responses:   responses,
	}, handler.handleRenameConnectedAccount)
}

func (h connectedAccountHandler) handleRenameConnectedAccount(ctx context.Context, in *accountRenameInput) (*httpapi.Output[renamedAccount], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	account, err := h.accounts.Rename(ctx, memberID, in.ID, in.Body.Name)
	if err != nil {
		return nil, renameConnectedAccountProblem(err)
	}
	return httpapi.Data(renamedAccount{Account: connectedAccountOf(account)}), nil
}

// renameConnectedAccountProblem maps the errors of renaming an account.
func renameConnectedAccountProblem(err error) error {
	var message string
	switch {
	case errors.Is(err, connectedaccount.ErrNameTooLong):
		// Huma's own maxLength failure reads the same, so the response does
		// not depend on which check refused the name.
		message = fmt.Sprintf("Use at most %d characters.", connectedaccount.MaxNameLength)
	case errors.Is(err, connectedaccount.ErrNameInvalid):
		message = "Enter a name without line breaks or other control characters."
	default:
		return connectedAccountProblem(err)
	}
	return httpapi.InvalidInput(httpapi.InputError{Location: "body.name", Message: message})
}

type disconnectedAccount struct {
	Account connectedAccount `json:"account" doc:"The account as it was before disconnecting."`
}

func registerDisconnectConnectedAccount(api *httpapi.API, handler connectedAccountHandler) {
	responses := api.ProblemResponses(http.StatusNotFound)
	accountNotFoundResponse(responses)

	huma.Register(api.Member(), huma.Operation{
		OperationID: "disconnectConnectedAccount",
		Method:      http.MethodDelete,
		Path:        connectedAccountsPath + "/{id}",
		Summary:     "Disconnect Account",
		Tags:        []string{tagConnectedAccounts},
		Description: "Deletes a connected account and everything amplop keeps for it. " +
			"Afterwards amplop asks Google to end its permission, unless another member connected the same Google account.",
		Responses: responses,
	}, handler.handleDisconnectConnectedAccount)
}

func (h connectedAccountHandler) handleDisconnectConnectedAccount(ctx context.Context, in *connectedAccountInput) (*httpapi.Output[disconnectedAccount], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	account, err := h.accounts.Disconnect(ctx, memberID, in.ID)
	if err != nil {
		return nil, connectedAccountProblem(err)
	}
	return httpapi.Data(disconnectedAccount{Account: connectedAccountOf(account)}), nil
}
