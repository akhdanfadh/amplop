package mailapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/outgoingmessage"
)

type sendAgainInput struct {
	ID   uuid.UUID `path:"id" format:"uuid" doc:"Outgoing message ID."`
	Body *messageEdits
}

// messageEdits is the content of a copy sent again with edits; the limits
// are a new message's ([newOutgoingMessage]).
type messageEdits struct {
	To      []string `json:"to" nullable:"false" format:"idn-email" maxLength:"254" doc:"To, Cc, and Bcc together need at least one address."`
	Cc      []string `json:"cc" nullable:"false" format:"idn-email" maxLength:"254"`
	Bcc     []string `json:"bcc" nullable:"false" format:"idn-email" maxLength:"254"`
	Subject string   `json:"subject" doc:"May be empty. No line breaks or other control characters. A reply's must be its own (reply in Get Outgoing Message)."`
	Body    string   `json:"body" doc:"Plain text."`
}

// TransformSchema limits the edits with a new message's limits.
func (messageEdits) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return withContentLimits(s)
}

func registerSendMessageAgain(api *httpapi.API, handler outgoingMessageHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "sendMessageAgain",
		Method:      http.MethodPost,
		Path:        outgoingMessagesPath + "/{id}/send-again",
		Summary:     "Send Message Again",
		Tags:        []string{tagOutgoingMessages},
		Description: "Saves a copy of a failed or unknown message, waiting to be sent from the same account's current address, and returns the copy. " +
			"With a body, the copy has the body's recipients, subject, and text instead of the message's, checked as a new message's; this is how a message Gmail refused is edited and sent. A reply's copy keeps its threading and subject either way. " +
			"The message then names the copy in sentAgainAs, and sending it again returns the same copy, so it is sent again at most once; with a body other than the copy's content, that is refused. " +
			sendLimitDescription(),
		DefaultStatus: http.StatusCreated,
		Responses:     sendMessageAgainResponses(api),
		Extensions:    httpapi.Idempotent(),
	}, handler.handleSendMessageAgain)
}

func (h outgoingMessageHandler) handleSendMessageAgain(ctx context.Context, in *sendAgainInput) (*httpapi.Output[outgoingMessage], error) {
	// Save the copy, which a background job sends.
	var edits *outgoingmessage.Content
	if in.Body != nil {
		edits = &outgoingmessage.Content{To: in.Body.To, Cc: in.Body.Cc, Bcc: in.Body.Bcc, Subject: in.Body.Subject, Body: in.Body.Body}
	}
	memberID := httpapi.CallerFrom(ctx).MemberID
	message, err := h.service.SendAgain(ctx, memberID, in.ID, edits)
	if err != nil {
		return nil, sendMessageAgainProblem(err)
	}
	return httpapi.Data(outgoingMessageOf(message)), nil
}

func sendMessageAgainResponses(api *httpapi.API) map[string]*huma.Response {
	responses := outgoingMessageResponses(api, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	sendResponses(responses)

	// Two more 409 meanings, each with its own type.
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description += " Or the message is waiting, sending, or sent, so only a failed or unknown one is sent again. " +
		"Or it was already sent again with other content than the body's; sentAgainAs names that copy."
	conflict.Content[httpapi.ProblemContentType].Examples["notSendableAgain"] = &huma.Example{Value: sendMessageAgainProblem(outgoingmessage.ErrNotSendableAgain)}
	conflict.Content[httpapi.ProblemContentType].Examples["sentAgainOtherwise"] = &huma.Example{Value: sendMessageAgainProblem(outgoingmessage.ErrSentAgainOtherwise)}

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The body's inputs are invalid, or change a reply's subject."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"noRecipients":     {Value: sendMessageAgainProblem(outgoingmessage.ErrNoRecipients)},
		"replySubject":     {Value: sendMessageAgainProblem(outgoingmessage.ErrReplySubject)},
		"invalidRecipient": {Value: sendMessageAgainProblem(&outgoingmessage.RecipientError{Field: outgoingmessage.FieldTo, Index: 0})},
	}
	return responses
}

// sendMessageAgainProblem maps the errors of sending a message again, with or
// without edits.
func sendMessageAgainProblem(err error) error {
	switch {
	case errors.Is(err, outgoingmessage.ErrNotSendableAgain):
		return httpapi.NewProblem(http.StatusConflict, notSendableAgainType, "Message not sendable again", "Only a failed message, or one whose outcome is unknown, can be sent again.")
	case errors.Is(err, outgoingmessage.ErrSentAgainOtherwise):
		return httpapi.NewProblem(http.StatusConflict, sentAgainOtherwiseType, "Message sent again otherwise", "This message was already sent again with other content. Its sentAgainAs names that copy.")
	case errors.Is(err, outgoingmessage.ErrReplySubject):
		return httpapi.InvalidInput(httpapi.InputError{Location: "body.subject", Message: "A reply keeps the subject of the message it answers."})
	default:
		return outgoingMessageSendProblem(err)
	}
}

func registerDismissOutgoingMessage(api *httpapi.API, handler outgoingMessageHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "dismissOutgoingMessage",
		Method:      http.MethodPost,
		Path:        outgoingMessagesPath + "/{id}/dismiss",
		Summary:     "Dismiss Outgoing Message",
		Tags:        []string{tagOutgoingMessages},
		Description: "Marks a failed or unknown message dismissed, so it is no longer outstanding: the member gave up on it, or found it in the account's Sent folder. " +
			"It keeps its status and can still be sent again. Dismissing a message already dismissed or sent again returns it unchanged, as it already needs nothing more. Nothing is sent, so Gmail need not be set up.",
		Responses:  dismissOutgoingMessageResponses(api),
		Extensions: httpapi.Idempotent(),
	}, handler.handleDismissOutgoingMessage)
}

func (h outgoingMessageHandler) handleDismissOutgoingMessage(ctx context.Context, in *outgoingMessageInput) (*httpapi.Output[outgoingMessage], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	message, err := h.service.Dismiss(ctx, memberID, in.ID)
	if err != nil {
		return nil, dismissOutgoingMessageProblem(err)
	}
	return httpapi.Data(outgoingMessageOf(message)), nil
}

func dismissOutgoingMessageResponses(api *httpapi.API) map[string]*huma.Response {
	responses := outgoingMessageResponses(api, http.StatusConflict)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The message is waiting, sending, or sent, so it never needed dismissing."
	conflict.Content[httpapi.ProblemContentType].Example = dismissOutgoingMessageProblem(outgoingmessage.ErrNotDismissible)
	return responses
}

// dismissOutgoingMessageProblem maps the errors of dismissing a message.
func dismissOutgoingMessageProblem(err error) error {
	if errors.Is(err, outgoingmessage.ErrNotDismissible) {
		return httpapi.NewProblem(http.StatusConflict, notDismissibleType, "Message not dismissible", "Only a failed message, or one whose outcome is unknown, can be dismissed.")
	}
	return outgoingMessageProblem(err)
}
