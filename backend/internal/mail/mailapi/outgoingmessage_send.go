package mailapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/outgoingmessage"
)

type outgoingMessageSendInput struct {
	IdempotencyKeyInput
	Body newOutgoingMessage
}

// idempotencyKeyInput is the Idempotency-Key header of a request that saves
// a message.
type idempotencyKeyInput struct {
	IdempotencyKey string `header:"Idempotency-Key" required:"true" pattern:"^(\"[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12}\"|[0-9A-Fa-f]{8}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{4}-[0-9A-Fa-f]{12})$" doc:"A new UUID for each message the client means to send, reused for every attempt to send that message, as a quoted string per the IETF Idempotency-Key draft, e.g. \"8e03978e-40d5-43e8-bc93-6894a57f9324\"; a bare UUID is accepted too. A repeat with the same key and request returns the message the first saved; with another request it is refused. Keys are the signed-in account's own, and a key lasts as long as its message."`
}

// IdempotencyKeyInput names idempotencyKeyInput for embedding, as
// [OutgoingMessageSummary] does.
type IdempotencyKeyInput = idempotencyKeyInput

// parseKey returns the UUID in the header, or a 422 problem naming it.
func (in idempotencyKeyInput) parseKey() (uuid.UUID, error) {
	key, err := parseIdempotencyKey(in.IdempotencyKey)
	if err != nil {
		return uuid.UUID{}, httpapi.InvalidInput(httpapi.InputError{Location: "header.Idempotency-Key", Message: "Enter a valid value."})
	}
	return key, nil
}

// newOutgoingMessage is a message to send. Its limits are amplop's choices.
type newOutgoingMessage struct {
	ConnectedAccountID int64    `json:"connectedAccountId" minimum:"1" doc:"The sending account, one of the signed-in account's connected accounts."`
	To                 []string `json:"to" nullable:"false" format:"idn-email" maxLength:"254" doc:"To, Cc, and Bcc together need at least one address."`
	Cc                 []string `json:"cc" nullable:"false" format:"idn-email" maxLength:"254"`
	Bcc                []string `json:"bcc" nullable:"false" format:"idn-email" maxLength:"254"`
	Subject            string   `json:"subject" doc:"May be empty. No line breaks or other control characters."`
	Body               string   `json:"body" doc:"Plain text."`
}

// TransformSchema limits the message's content with outgoingmessage's own
// limits.
func (newOutgoingMessage) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return withContentLimits(s)
}

func registerSendMessage(api *httpapi.API, handler outgoingMessageHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "sendMessage",
		Method:      http.MethodPost,
		Path:        outgoingMessagesPath,
		Summary:     "Send Message",
		Tags:        []string{tagOutgoingMessages},
		Description: "Saves a message from one of the signed-in account's connected accounts, waiting to be sent, and returns it. A background job sends it; read it again to follow its status. " +
			sendLimitDescription(),
		DefaultStatus: http.StatusCreated,
		Responses:     sendMessageResponses(api),
		Extensions:    httpapi.Idempotent(),
	}, handler.handleSendMessage)
}

func (h outgoingMessageHandler) handleSendMessage(ctx context.Context, in *outgoingMessageSendInput) (*httpapi.Output[outgoingMessage], error) {
	key, err := in.parseKey()
	if err != nil {
		return nil, err
	}

	// Save the message, which a background job sends.
	memberID := httpapi.CallerFrom(ctx).MemberID
	message, err := h.service.Create(ctx, memberID, outgoingmessage.Draft{
		ConnectedAccountID: in.Body.ConnectedAccountID,
		IdempotencyKey:     key,
		Content: outgoingmessage.Content{
			To:      in.Body.To,
			Cc:      in.Body.Cc,
			Bcc:     in.Body.Bcc,
			Subject: in.Body.Subject,
			Body:    in.Body.Body,
		},
	})
	if err != nil {
		return nil, outgoingMessageSendProblem(err)
	}
	return httpapi.Data(outgoingMessageOf(message)), nil
}

// parseIdempotencyKey returns the UUID in an Idempotency-Key header value:
// a Structured Field string, as the IETF draft defines it
// (draft-ietf-httpapi-idempotency-key-header-08, section 2.1), or a bare
// UUID, as Stripe's clients send it. A UUID needs no escape inside quotes, so
// one pair of surrounding quotes is the whole string syntax it can use.
func parseIdempotencyKey(value string) (uuid.UUID, error) {
	if unquoted, ok := strings.CutPrefix(value, `"`); ok {
		value, ok = strings.CutSuffix(unquoted, `"`)
		if !ok {
			return uuid.UUID{}, errUnbalancedQuote
		}
	}
	// Only the hyphenated form, which the contract's pattern states; Parse
	// also takes braces, a URN, and no hyphens.
	if len(value) != len("8e03978e-40d5-43e8-bc93-6894a57f9324") {
		return uuid.UUID{}, errKeyForm
	}
	return uuid.Parse(value)
}

var (
	errUnbalancedQuote = errors.New("idempotency key opens a quote it does not close")
	errKeyForm         = errors.New("idempotency key is not a hyphenated UUID")
)

func sendMessageResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	sendResponses(responses)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs are invalid, the sending account is not one of the signed-in account's, or the Idempotency-Key was used for another request."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"noRecipients":     {Value: outgoingMessageSendProblem(outgoingmessage.ErrNoRecipients)},
		"noAccount":        {Value: outgoingMessageSendProblem(connectedaccount.ErrNotFound)},
		"keyReused":        {Value: outgoingMessageSendProblem(outgoingmessage.ErrKeyReused)},
		"invalidRecipient": {Value: outgoingMessageSendProblem(&outgoingmessage.RecipientError{Field: outgoingmessage.FieldCc, Index: 2})},
	}
	return responses
}

type replyInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"The synchronized message the reply answers."`
	IdempotencyKeyInput
	Body newReply
}

// newReply is a reply to send: a message to send without a subject, which
// the reply takes from the answered message.
type newReply struct {
	ConnectedAccountID int64    `json:"connectedAccountId" minimum:"1" doc:"The sending account, one of the signed-in account's connected accounts. It need not be the account that holds the answered message."`
	To                 []string `json:"to" nullable:"false" format:"idn-email" maxLength:"254" doc:"To, Cc, and Bcc together need at least one address."`
	Cc                 []string `json:"cc" nullable:"false" format:"idn-email" maxLength:"254"`
	Bcc                []string `json:"bcc" nullable:"false" format:"idn-email" maxLength:"254"`
	Body               string   `json:"body" doc:"Plain text."`
}

// TransformSchema limits the reply's content with outgoingmessage's own
// limits.
func (newReply) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return withContentLimits(s)
}

func registerReplyToMessage(api *httpapi.API, handler outgoingMessageHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "replyToMessage",
		Method:      http.MethodPost,
		Path:        messagesPath + "/{id}/replies",
		Summary:     "Reply to Message",
		Tags:        []string{tagOutgoingMessages},
		Description: "Saves a reply to one of the signed-in account's messages, from one of its connected accounts, waiting to be sent, and returns it as an outgoing message. " +
			fmt.Sprintf("Its subject is the answered message's, cut at %d characters, with \"Re: \" added when it has none and still fits, and it carries the In-Reply-To and References headers that thread it when the answered message has a valid Message-ID. ", outgoingmessage.MaxSubjectLength) +
			"Sent from the account that holds the answered message, it asks Gmail for that message's thread; from another account, it carries only the headers and starts a new thread in that account's Gmail. " +
			sendLimitDescription(),
		DefaultStatus: http.StatusCreated,
		Responses:     replyToMessageResponses(api),
		Extensions:    httpapi.Idempotent(),
	}, handler.handleReplyToMessage)
}

func (h outgoingMessageHandler) handleReplyToMessage(ctx context.Context, in *replyInput) (*httpapi.Output[outgoingMessage], error) {
	key, err := in.parseKey()
	if err != nil {
		return nil, err
	}

	// Save the reply, which a background job sends.
	memberID := httpapi.CallerFrom(ctx).MemberID
	message, err := h.service.Reply(ctx, memberID, outgoingmessage.Reply{
		ConnectedAccountID: in.Body.ConnectedAccountID,
		IdempotencyKey:     key,
		AnsweredMessageID:  in.ID,
		To:                 in.Body.To,
		Cc:                 in.Body.Cc,
		Bcc:                in.Body.Bcc,
		Body:               in.Body.Body,
	})
	if err != nil {
		return nil, replyToMessageProblem(err)
	}
	return httpapi.Data(outgoingMessageOf(message)), nil
}

func replyToMessageResponses(api *httpapi.API) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict, http.StatusUnprocessableEntity, http.StatusTooManyRequests)
	sendResponses(responses)

	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The signed-in account has no message with this id, e.g. a sync deleted it."
	notFound.Content[httpapi.ProblemContentType].Example = replyToMessageProblem(outgoingmessage.ErrAnsweredNotFound)

	invalid := responses[strconv.Itoa(http.StatusUnprocessableEntity)]
	invalid.Description = "The request inputs are invalid, the sending account is not one of the signed-in account's, or the Idempotency-Key was used for another request."
	invalid.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"noRecipients": {Value: replyToMessageProblem(outgoingmessage.ErrNoRecipients)},
		"noAccount":    {Value: replyToMessageProblem(connectedaccount.ErrNotFound)},
		"keyReused":    {Value: replyToMessageProblem(outgoingmessage.ErrKeyReused)},
	}
	return responses
}

// replyToMessageProblem maps the errors of replying to a message.
func replyToMessageProblem(err error) error {
	if errors.Is(err, outgoingmessage.ErrAnsweredNotFound) {
		return messageNotFound()
	}
	return outgoingMessageSendProblem(err)
}
