package mailapi

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/util/memberid"
)

const outgoingMessagesPath = "/outgoing-messages"

const (
	outgoingMessageNotFoundType      = httpapi.ProblemPrefix + "outgoing-message-not-found"
	sendingAccountNeedsReconnectType = httpapi.ProblemPrefix + "sending-account-needs-reconnect"
	notSendableAgainType             = httpapi.ProblemPrefix + "not-sendable-again"
	sentAgainOtherwiseType           = httpapi.ProblemPrefix + "sent-again-otherwise"
	notDismissibleType               = httpapi.ProblemPrefix + "not-dismissible"
	idempotencyKeyReusedType         = httpapi.ProblemPrefix + "idempotency-key-reused"
	sendThrottledType                = httpapi.ProblemPrefix + "send-throttled"
)

// sendLimitDescription states the member's send limit, which
// outgoingmessage counts.
const sendLimitDescription = "Sending counts toward the signed-in account's limit of 30 messages per 15 minutes and 200 per 24 hours, from all its connected accounts."

type outgoingMessageService interface {
	Create(ctx context.Context, memberID memberid.ID, draft outgoingmessage.Draft) (outgoingmessage.Message, error)
	Reply(ctx context.Context, memberID memberid.ID, reply outgoingmessage.Reply) (outgoingmessage.Message, error)
	SendAgain(ctx context.Context, memberID memberid.ID, messageID uuid.UUID, edits *outgoingmessage.Content) (outgoingmessage.Message, error)
	Dismiss(ctx context.Context, memberID memberid.ID, messageID uuid.UUID) (outgoingmessage.Message, error)
	Get(ctx context.Context, memberID memberid.ID, messageID uuid.UUID) (outgoingmessage.Message, error)
	List(ctx context.Context, memberID memberid.ID) ([]outgoingmessage.Message, error)
}

type outgoingMessageHandler struct {
	service   outgoingMessageService
	providers offeredProviders
}

func registerOutgoingMessages(api *httpapi.API, service outgoingMessageService, providers offeredProviders) {
	handler := outgoingMessageHandler{service: service, providers: providers}

	registerOutgoingMessageSend(api, handler)
	registerReplyToMessage(api, handler)
	registerOutgoingMessageList(api, handler)
	registerOutgoingMessageRead(api, handler)
	registerSendAgain(api, handler)
	registerOutgoingMessageDismissal(api, handler)
}

// outgoingMessageSummary is an outgoing message without its body, as the
// list shows it. Gmail's IDs for it stay on the server.
type outgoingMessageSummary struct {
	ID                 uuid.UUID                `json:"id" format:"uuid"`
	ConnectedAccountID int64                    `json:"connectedAccountId" doc:"The sending account. Disconnecting it deletes the message."`
	From               string                   `json:"from" doc:"The sending account's address when the message was saved."`
	To                 []string                 `json:"to" nullable:"false"`
	Cc                 []string                 `json:"cc" nullable:"false"`
	Bcc                []string                 `json:"bcc" nullable:"false"`
	Subject            string                   `json:"subject"`
	Status             outgoingmessage.Status   `json:"status" enum:"waiting,sending,sent,failed,unknown" doc:"waiting: saved, not started. sending: in progress. sent: Gmail accepted it. failed: not sent, for failure's reason. unknown: it may have reached Gmail, and amplop cannot tell; check the account's Sent folder before sending it again."`
	Failure            *outgoingmessage.Failure `json:"failure" nullable:"true" enum:"refused,sending-limit,needs-reconnect,token-unreadable,deactivated,sender-changed,gave-up" doc:"Why the message failed; null unless status is failed. refused: Gmail refused the message; send it again with edits. sending-limit: Gmail's daily sending limit for the account. needs-reconnect and token-unreadable: reconnect the account. deactivated: the account's member was deactivated. sender-changed: Gmail names the account by another address, which amplop has now saved. gave-up: Google did not take the message after several tries, e.g. it could not be reached."`
	SentAgainAs        *uuid.UUID               `json:"sentAgainAs" nullable:"true" format:"uuid" doc:"The copy this failed or unknown message was sent again as, with or without edits; null until then."`
	DismissedAt        *time.Time               `json:"dismissedAt" nullable:"true" doc:"When the member dismissed this failed or unknown message (Dismiss Outgoing Message); null until then."`
	Outstanding        bool                     `json:"outstanding" doc:"Whether the message still needs the member: waiting or sending, or failed or unknown and neither sent again nor dismissed. List Outgoing Messages lists these first."`
	Reply              bool                     `json:"reply" doc:"Whether the message answers another, carrying the In-Reply-To and References headers that thread it. A reply sent again keeps its subject, so edits to it keep the subject too."`
	CreatedAt          time.Time                `json:"createdAt"`
	SentAt             *time.Time               `json:"sentAt" nullable:"true" doc:"When Gmail took the message: Gmail's own time for it when amplop found it in Sent after an unanswered send, otherwise when Gmail answered the send. Null unless status is sent."`
	// Listed here, so every client offers only what the service accepts
	// instead of restating its rule (AGENTS.md, "API contract").
	AllowedActions []outgoingmessage.Action `json:"allowedActions" nullable:"false" doc:"What the member can ask of this message now: send-again (Send Message Again) while it is failed or unknown and its sending account lists send in its own allowedActions. A message already sent again keeps send-again whatever its account's state, as it returns the same copy, while Gmail is set up. dismiss (Dismiss Outgoing Message) while it is outstanding and failed or unknown, whatever its account's state. A listed action can still be refused when the message or its account changed since this read, when the member was deactivated, or when they sent too many messages recently. Clients ignore values they don't know."`
}

// TransformSchema lets failure be null and lists allowedActions' values.
func (outgoingMessageSummary) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return withActionEnum(withNullEnum(s, "failure"))
}

// OutgoingMessageSummary names outgoingMessageSummary for embedding.
//
// NOTE: Huma leaves out the fields of an embedded struct whose field name is
// unexported, though encoding/json sends them; embedding this alias gives
// the field an exported name.
type OutgoingMessageSummary = outgoingMessageSummary

// outgoingMessage is an outgoing message with its body.
type outgoingMessage struct {
	OutgoingMessageSummary
	Body string `json:"body" doc:"Plain text."`
}

// TransformSchema lets failure be null and lists allowedActions' values.
func (outgoingMessage) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	return withActionEnum(withNullEnum(s, "failure"))
}

// withActionEnum lists the values of s's allowedActions from
// [outgoingmessage.Actions].
func withActionEnum(s *huma.Schema) *huma.Schema {
	values := make([]any, 0, len(outgoingmessage.Actions))
	for _, action := range outgoingmessage.Actions {
		values = append(values, string(action))
	}
	s.Properties["allowedActions"].Items.Enum = values
	return s
}

// withNullEnum adds null to the enum of s's nullable property name.
//
// NOTE: Huma writes a nullable field's type as [string, null] but leaves
// null out of its enum, which JSON Schema then refuses.
func withNullEnum(s *huma.Schema, name string) *huma.Schema {
	property := s.Properties[name]
	if property != nil && property.Nullable && len(property.Enum) > 0 {
		property.Enum = append(property.Enum, nil)
	}
	return s
}

// outgoingMessageSummaryOf returns message as the list shows it; offered
// says whether Gmail's client is set up, which its actions need.
func outgoingMessageSummaryOf(message outgoingmessage.Message, offered bool) outgoingMessageSummary {
	summary := outgoingMessageSummary{
		ID:                 message.ID,
		ConnectedAccountID: message.ConnectedAccountID,
		From:               message.From,
		To:                 message.To,
		Cc:                 message.Cc,
		Bcc:                message.Bcc,
		Subject:            message.Subject,
		Status:             message.Status,
		SentAgainAs:        message.SentAgainAs,
		DismissedAt:        message.DismissedAt,
		Outstanding:        message.Outstanding(),
		Reply:              message.Reply(),
		CreatedAt:          message.CreatedAt,
		SentAt:             message.SentAt,
		// Empty, not nil: the contract promises a list, never null.
		AllowedActions: append(make([]outgoingmessage.Action, 0, len(outgoingmessage.Actions)), message.AllowedActions(offered)...),
	}
	if message.Failure != "" {
		summary.Failure = &message.Failure
	}
	return summary
}

// outgoingMessageOf returns message with its body, offered as
// [outgoingMessageSummaryOf] takes it.
func outgoingMessageOf(message outgoingmessage.Message, offered bool) outgoingMessage {
	return outgoingMessage{OutgoingMessageSummary: outgoingMessageSummaryOf(message, offered), Body: message.Body}
}

type outgoingMessageInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Outgoing message ID."`
}

// outgoingMessageProblem maps the errors the operations share.
func outgoingMessageProblem(err error) error {
	switch {
	case errors.Is(err, outgoingmessage.ErrNotFound):
		return httpapi.NewProblem(http.StatusNotFound, outgoingMessageNotFoundType, "Message not found", "The message does not exist.")
	case errors.Is(err, connectedaccount.ErrNeedsReconnect):
		return httpapi.NewProblem(http.StatusConflict, sendingAccountNeedsReconnectType, "Account needs reconnecting", "Google stopped accepting the sending account's permission. Reconnect it to send.")
	// The same type: either way the member reconnects the account.
	case errors.Is(err, connectedaccount.ErrTokenUnreadable):
		return httpapi.NewProblem(http.StatusConflict, sendingAccountNeedsReconnectType, "Account needs reconnecting", "amplop can't open the permission it saved for the sending account. Reconnect it to send.")
	case errors.Is(err, errGmailNotConfigured):
		return httpapi.NewProblem(http.StatusConflict, gmailNotConfiguredType, "Gmail not configured", "Gmail accounts can't send until an administrator sets up a Google client.")
	case errors.Is(err, outgoingmessage.ErrThrottled):
		return httpapi.RetryAfter(httpapi.NewProblem(http.StatusTooManyRequests, sendThrottledType, "Too many messages", "Too many messages were sent recently."), err)
	// The member was deactivated after the session was checked.
	case errors.Is(err, connectedaccount.ErrDeactivated):
		return httpapi.Unauthenticated()
	default:
		return err
	}
}

// outgoingMessageSendProblem maps the errors of sending a new message.
func outgoingMessageSendProblem(err error) error {
	var input httpapi.InputError
	switch {
	case errors.Is(err, outgoingmessage.ErrKeyReused):
		return httpapi.NewProblem(http.StatusUnprocessableEntity, idempotencyKeyReusedType, "Idempotency key reused", "This Idempotency-Key was used for another request. Use a new key for a new message.")
	case errors.Is(err, connectedaccount.ErrNotFound):
		input = httpapi.InputError{Location: "body.connectedAccountId", Message: "Choose one of your connected accounts."}
	case errors.Is(err, outgoingmessage.ErrNoRecipients):
		input = httpapi.InputError{Location: "body.to", Message: "Add at least one recipient."}
	case errors.Is(err, outgoingmessage.ErrSubjectInvalid):
		input = httpapi.InputError{Location: "body.subject", Message: "Enter a subject without line breaks or other control characters."}
	case errors.Is(err, outgoingmessage.ErrBodyInvalid):
		input = httpapi.InputError{Location: "body.body", Message: "Enter text without NUL characters."}
	default:
		if recipient, ok := errors.AsType[*outgoingmessage.RecipientError](err); ok {
			return httpapi.InvalidEmail("body." + string(recipient.Field) + "[" + strconv.Itoa(recipient.Index) + "]")
		}
		if count, ok := errors.AsType[*outgoingmessage.TooManyRecipientsError](err); ok {
			// Huma's own maxItems failure reads the same, so the response
			// does not depend on which check refused the list.
			input = httpapi.InputError{Location: "body." + string(count.Field), Message: httpapi.MaxItemsMessage(outgoingmessage.MaxRecipients)}
			break
		}
		return outgoingMessageProblem(err)
	}
	return httpapi.InvalidInput(input)
}

// outgoingMessageResponses documents the failures of an operation on one
// message.
func outgoingMessageResponses(api *httpapi.API, statuses ...int) map[string]*huma.Response {
	responses := api.ProblemResponses(append([]int{http.StatusNotFound}, statuses...)...)
	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The signed-in account has no outgoing message with this id."
	notFound.Content[httpapi.ProblemContentType].Example = outgoingMessageProblem(outgoingmessage.ErrNotFound)
	return responses
}

// sendResponses adds the failures every send shares to responses.
func sendResponses(responses map[string]*huma.Response) {
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The sending account needs reconnecting: Google stopped accepting its permission, or no key amplop has opens the permission it saved. Nothing is sent from it until its permission is usable again. " +
		"Or no Google client is configured, so Gmail is not offered and nothing is saved. The account's allowedActions in List Connected Accounts says whether it can send now."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"needsReconnect":     {Value: outgoingMessageProblem(connectedaccount.ErrNeedsReconnect)},
		"tokenUnreadable":    {Value: outgoingMessageProblem(connectedaccount.ErrTokenUnreadable)},
		"gmailNotConfigured": {Value: outgoingMessageProblem(errGmailNotConfigured)},
	}

	throttled := responses[strconv.Itoa(http.StatusTooManyRequests)]
	throttled.Description = "Too many messages were sent recently."
	throttled.Content[httpapi.ProblemContentType].Example = outgoingMessageProblem(outgoingmessage.ErrThrottled)
}

// offered reports whether the sending accounts' provider's client is set
// up. Gmail is the only provider, so the sending account is Gmail's.
func (h outgoingMessageHandler) offered() bool {
	return h.providers.offered(connectedaccount.ProviderGmail)
}

// refuseUnoffered returns the refusal of a send when no client for the
// sending account's provider is set up, and nil otherwise.
//
// DESIGN: refused before the message is saved: without the client no
// worker sends Gmail, so a saved message would wait forever.
func (h outgoingMessageHandler) refuseUnoffered() error {
	if !h.offered() {
		return outgoingMessageProblem(errGmailNotConfigured)
	}
	return nil
}
