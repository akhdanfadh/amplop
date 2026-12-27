package mailapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/label"
	"amplop/internal/mail/provider"
)

const labelsPath = "/labels"

type labelHandler struct {
	labels *label.Service
}

func registerLabels(api *httpapi.API, labels *label.Service) {
	handler := labelHandler{labels: labels}
	registerCreateLabel(api, handler)
	registerEditLabel(api, handler)
	registerDeleteLabel(api, handler)
}

// labelResource is one of the member's labels, as List Places shows it.
type labelResource struct {
	ID        uuid.UUID  `json:"id" format:"uuid" doc:"The label's id: a place of List Conversations and List Places."`
	AccountID int64      `json:"accountId" doc:"The connected account it belongs to."`
	Name      string     `json:"name" doc:"Its own name under its parent, as the provider saved it, e.g. with its white space collapsed, and as List Places names it."`
	Parent    *uuid.UUID `json:"parent" nullable:"true" format:"uuid" doc:"The label it nests under; null at the top."`
}

// labelResourceOf converts l.
func labelResourceOf(l label.Label) labelResource {
	resource := labelResource{ID: l.ID, AccountID: l.AccountID, Name: l.Name}
	if l.Parent != uuid.Nil() {
		parent := l.Parent
		resource.Parent = &parent
	}
	return resource
}

// parentOf returns parent, or [uuid.Nil] for none.
func parentOf(parent *uuid.UUID) uuid.UUID {
	if parent == nil {
		return uuid.Nil()
	}
	return *parent
}

// The texts of a label's 422s, at body.name or body.parent.
const (
	labelNameTooLongMessage  = "Too long with the names of the labels it's under."
	labelNameReservedMessage = "Gmail keeps this name for its own labels."
	labelNameTakenMessage    = "This account already has a label with this name."
	labelParentMessage       = "Choose one of this account's labels, not this one or one inside it."
)

// labelProblem maps the errors of changing a label.
func labelProblem(err error) error {
	var input httpapi.InputError
	switch {
	case errors.Is(err, label.ErrNotFound):
		return labelNotFoundProblem()
	case errors.Is(err, connectedaccount.ErrNotFound), errors.Is(err, connectedaccount.ErrDeactivated):
		return connectedAccountProblem(err)
	case errors.Is(err, provider.ErrNotConfigured):
		return httpapi.NewProblem(http.StatusConflict, gmailNotConfiguredType, "Gmail not configured", "Labels can't be changed until an administrator sets up a Google client.")
	case errors.Is(err, connectedaccount.ErrNeedsReconnect), errors.Is(err, connectedaccount.ErrTokenUnreadable):
		return httpapi.NewProblem(http.StatusConflict, accountNeedsReconnectType, "Account needs reconnecting", "The label's account no longer opens. Reconnect it to change its labels.")
	// The provider budget ran out in a step of amplop's own, not in a call to
	// the provider.
	case errors.Is(err, provider.ErrOwnStepOutOfTime):
		return httpapi.ServiceBusy(err)
	// [provider.ErrAccessTokenRefused] means that a new token was handed
	// out since ([connectedaccount.Service.AfterRefusal]).
	case errors.Is(err, provider.ErrBusy), errors.Is(err, provider.ErrAccessTokenRefused),
		errors.Is(err, connectedaccount.ErrRefreshFailed), errors.Is(err, connectedaccount.ErrCredentialChanged):
		return huma.ErrorWithHeaders(labelProviderBusyProblem(err), http.Header{httpapi.RetryAfterHeader: {httpapi.RetryAfterSeconds(providerBusyRetry)}})
	// Huma's pattern check refuses a name of ASCII white space first, in
	// the same words: Go's \S is any but [\t\n\f\r ] (pkg.go.dev,
	// regexp/syntax). One of other white space alone, e.g. a no-break
	// space, reaches here.
	case errors.Is(err, label.ErrNameBlank):
		input = httpapi.InputError{Location: "body.name", Message: "Enter a valid value."}
	case errors.Is(err, label.ErrNameTooLong):
		input = httpapi.InputError{Location: "body.name", Message: labelNameTooLongMessage}
	case errors.Is(err, label.ErrNameReserved):
		input = httpapi.InputError{Location: "body.name", Message: labelNameReservedMessage}
	case errors.Is(err, label.ErrNameTaken):
		input = httpapi.InputError{Location: "body.name", Message: labelNameTakenMessage}
	case errors.Is(err, label.ErrInvalidParent):
		input = httpapi.InputError{Location: "body.parent", Message: labelParentMessage}
	default:
		separator, ok := errors.AsType[*label.SeparatorError](err)
		if !ok {
			return err
		}
		input = httpapi.InputError{Location: "body.name", Message: fmt.Sprintf("Can't contain %q.", separator.Separator)}
	}
	return httpapi.InvalidInput(input)
}

// labelProviderBusyProblem returns the 503 for a label's mail provider that
// refuses requests for now; [labelProblem] adds its Retry-After.
func labelProviderBusyProblem(cause error) *httpapi.Problem {
	return httpapi.NewFailure(cause, http.StatusServiceUnavailable, mailProviderBusyType, "Mail provider busy", "The label's mail provider is not answering right now. Try again shortly.")
}

// labelNotFoundProblem returns the problem for a label the member does not
// have. Reading a place's conversations and changing a label share it, so
// the type has one meaning, title, and detail.
func labelNotFoundProblem() error {
	return httpapi.NewProblem(http.StatusNotFound, labelNotFoundType, "Label not found", "The label does not exist. It may have been deleted.")
}

// labelResponses documents the failures of an operation that changes a
// label at its provider, with notFound as the 404's description and
// example, and a 422 when invalid holds examples.
func labelResponses(api *httpapi.API, notFound string, notFoundExample error, invalid map[string]*huma.Example) map[string]*huma.Response {
	statuses := []int{http.StatusNotFound, http.StatusConflict, http.StatusServiceUnavailable}
	if invalid != nil {
		statuses = append(statuses, http.StatusUnprocessableEntity)
	}
	responses := api.ProblemResponses(statuses...)

	missing := responses[strconv.Itoa(http.StatusNotFound)]
	missing.Description = notFound
	missing.Content[httpapi.ProblemContentType].Example = notFoundExample

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The account needs reconnecting: Google stopped accepting its permission, or no key amplop has opens the permission it saved. " +
		"Or no Google client is configured, so Gmail is not offered. The account's allowedActions in List Connected Accounts says whether its labels can change now."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"needsReconnect":     {Value: labelProblem(connectedaccount.ErrNeedsReconnect)},
		"gmailNotConfigured": {Value: labelProblem(provider.ErrNotConfigured)},
	}

	busy := responses[strconv.Itoa(http.StatusServiceUnavailable)]
	busy.Description = "The mail provider refuses requests for now, or took too long. Part of a change may be done; List Places shows the labels as the provider has them."
	busy.Content[httpapi.ProblemContentType].Example = labelProviderBusyProblem(provider.ErrBusy)

	if invalid != nil {
		unprocessable := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
		unprocessable.Description = "The name or parent is refused, by amplop or by the provider; errors[].location names the field."
		unprocessable.Content[httpapi.ProblemContentType].Examples = invalid
	}
	return responses
}

// labelInvalidExamples are the 422s of a name or parent.
func labelInvalidExamples() map[string]*huma.Example {
	return map[string]*huma.Example{
		"separator":     {Value: labelProblem(&label.SeparatorError{Separator: "/"})},
		"tooLong":       {Value: labelProblem(label.ErrNameTooLong)},
		"reserved":      {Value: labelProblem(label.ErrNameReserved)},
		"taken":         {Value: labelProblem(label.ErrNameTaken)},
		"invalidParent": {Value: labelProblem(label.ErrInvalidParent)},
	}
}

type labelCreateInput struct {
	Body labelCreateInputBody
}

// labelCreateInputBody is Create Label's body.
//
// DESIGN: Its name keeps the schema's, LabelCreateInputBody, which Huma
// gives an unnamed body after its field
// (https://pkg.go.dev/github.com/danielgtaylor/huma/v2#DefaultSchemaNamer).
type labelCreateInputBody struct {
	AccountID int64      `json:"accountId" minimum:"1" doc:"The connected account to make it in, one of the signed-in account's."`
	Name      string     `json:"name" pattern:"\\S" doc:"The label's own name, without the provider's separator, Gmail's /. The provider saves it its own way, e.g. Gmail collapses white space, and refuses a name it keeps, e.g. Inbox, one the account has where the label would be, in any case, and one too long with the names of the labels it is under."`
	Parent    *uuid.UUID `json:"parent" required:"true" nullable:"true" format:"uuid" doc:"The label of the same account to nest it under, by id from List Places; null for the top."`
}

// TransformSchema limits name with [label.MaxNameLength].
func (labelCreateInputBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	maxLength := label.MaxNameLength
	s.Properties["name"].MaxLength = &maxLength
	return s
}

func registerCreateLabel(api *httpapi.API, handler labelHandler) {
	responses := labelResponses(api, "The signed-in account has no connected account with this id.",
		connectedAccountProblem(connectedaccount.ErrNotFound), labelInvalidExamples())
	huma.Register(api.Member(), huma.Operation{
		OperationID: "createLabel",
		Method:      http.MethodPost,
		Path:        labelsPath,
		Summary:     "Create Label",
		Tags:        []string{tagLabels},
		Description: "Makes a label in one of the signed-in account's connected accounts, at its provider, and returns it as the provider saved it. " +
			"amplop then lists the account's labels at the provider and saves them, as a sync does.",
		DefaultStatus: http.StatusCreated,
		Responses:     responses,
	}, handler.handleCreateLabel)
}

func (h labelHandler) handleCreateLabel(ctx context.Context, in *labelCreateInput) (*httpapi.Output[labelResource], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	created, err := h.labels.Create(ctx, memberID, in.Body.AccountID, in.Body.Name, parentOf(in.Body.Parent))
	if err != nil {
		return nil, labelProblem(err)
	}
	return httpapi.Data(labelResourceOf(created)), nil
}

type labelInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"The label's id, from List Places."`
}

// NOTE: Huma reads no parameter of an embedded struct whose type is
// unexported, so the input repeats the id.
type labelEditInput struct {
	ID   uuid.UUID `path:"id" format:"uuid" doc:"The label's id, from List Places."`
	Body labelEditInputBody
}

// labelEditInputBody is Edit Label's body.
//
// DESIGN: Its name keeps the schema's, LabelEditInputBody, as
// [labelCreateInputBody]'s does.
type labelEditInputBody struct {
	Name   string     `json:"name" pattern:"\\S" doc:"The label's new own name, or the one it has, which may hold the separator when List Places shows it so; refused as in Create Label."`
	Parent *uuid.UUID `json:"parent" required:"true" nullable:"true" format:"uuid" doc:"The label of the same account to nest it under, or the one it is under; never itself or a label inside it. Null for the top."`
}

// TransformSchema limits name with [label.MaxNameLength].
func (labelEditInputBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	maxLength := label.MaxNameLength
	s.Properties["name"].MaxLength = &maxLength
	return s
}

func registerEditLabel(api *httpapi.API, handler labelHandler) {
	responses := labelResponses(api, "The signed-in account has no label with this id, e.g. deleted since.", labelNotFoundProblem(), labelInvalidExamples())
	huma.Register(api.Member(), huma.Operation{
		OperationID: "editLabel",
		Method:      http.MethodPatch,
		Path:        labelsPath + "/{id}",
		Summary:     "Edit Label",
		Tags:        []string{tagLabels},
		Description: "Renames a label, moves it under another of its account's labels or to the top, or both, at its provider, and returns it as the provider saved it. " +
			"The labels inside it follow, keeping their own names; its conversations stay in it. " +
			"A provider may do it in steps: when one fails, the rest of the change is not made, and List Places shows the labels as the provider has them.",
		Responses: responses,
	}, handler.handleEditLabel)
}

func (h labelHandler) handleEditLabel(ctx context.Context, in *labelEditInput) (*httpapi.Output[labelResource], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	edited, err := h.labels.Edit(ctx, memberID, in.ID, in.Body.Name, parentOf(in.Body.Parent))
	if err != nil {
		return nil, labelProblem(err)
	}
	return httpapi.Data(labelResourceOf(edited)), nil
}

type deletedLabels struct {
	Deleted []uuid.UUID `json:"deleted" nullable:"false" format:"uuid" doc:"The ids of the labels deleted: the label and each label inside it that amplop had."`
}

func registerDeleteLabel(api *httpapi.API, handler labelHandler) {
	responses := labelResponses(api, "The signed-in account has no label with this id, e.g. deleted since.", labelNotFoundProblem(), nil)
	huma.Register(api.Member(), huma.Operation{
		OperationID: "deleteLabel",
		Method:      http.MethodDelete,
		Path:        labelsPath + "/{id}",
		Summary:     "Delete Label",
		Tags:        []string{tagLabels},
		Description: "Deletes a label and every label inside it at its provider, the deepest first, and never their mail: their conversations keep their other places and stay in All mail. " +
			"A label already gone at the provider counts as deleted, so a delete that failed part way finishes when asked again.",
		Responses: responses,
	}, handler.handleDeleteLabel)
}

func (h labelHandler) handleDeleteLabel(ctx context.Context, in *labelInput) (*httpapi.Output[deletedLabels], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	deleted, err := h.labels.Delete(ctx, memberID, in.ID)
	if err != nil {
		return nil, labelProblem(err)
	}
	return httpapi.Data(deletedLabels{Deleted: deleted}), nil
}
