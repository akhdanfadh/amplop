package mailapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/provider"
)

const (
	messagesPath = "/messages"

	messageNotFoundType     = httpapi.ProblemPrefix + "message-not-found"
	messagePartNotFoundType = httpapi.ProblemPrefix + "message-part-not-found"
	messageUnreadableType   = httpapi.ProblemPrefix + "message-unreadable"
	mailProviderBusyType    = httpapi.ProblemPrefix + "mail-provider-busy"
)

// providerBusyRetry is the Retry-After of a request the mail provider
// refused for now, amplop's choice: Gmail's backoff reaches its 32 seconds
// within about a minute, while a member waits for the message. A used-up
// daily quota lasts for hours, and the answer does not tell it from another
// cause (the roadmap card "Show why a mail action failed, and retry all"
// tracks it:
// https://github.com/users/akhdanfadh/projects/2/views/1?pane=issue&itemId=319832987).
const providerBusyRetry = 30 * time.Second

type messageContentHandler struct {
	messageContent *messagecontent.Service
}

func registerMessageContent(api *httpapi.API, messageContent *messagecontent.Service) {
	handler := messageContentHandler{messageContent: messageContent}
	registerGetMessageContent(api, handler)
	registerGetMessageBody(api, handler)
	registerGetMessagePart(api, handler)
}

// messageNotFound returns the problem for a message the member does not
// have. The content operations and Reply to Message share it, so the
// type has one meaning, title, and detail.
func messageNotFound() error {
	return httpapi.NewProblem(http.StatusNotFound, messageNotFoundType, "Message not found", "The message does not exist. It may have been deleted.")
}

// messageContentProblem maps the errors of reading a message's content.
func messageContentProblem(err error) error {
	switch {
	// The provider no longer having it reads the same to the member.
	case errors.Is(err, messagecontent.ErrMessageNotFound), errors.Is(err, messagecontent.ErrGone),
		errors.Is(err, connectedaccount.ErrNotFound):
		return messageNotFound()
	// The member was deactivated after the session was checked.
	case errors.Is(err, connectedaccount.ErrDeactivated):
		return connectedAccountProblem(err)
	case errors.Is(err, provider.ErrNotConfigured):
		return httpapi.NewProblem(http.StatusConflict, gmailNotConfiguredType, "Gmail not configured", "The message can't be loaded until an administrator sets up a Google client.")
	case errors.Is(err, messagecontent.ErrPartNotFound):
		return httpapi.NewProblem(http.StatusNotFound, messagePartNotFoundType, "Part not found", "The message has no such part to show.")
	case errors.Is(err, messagecontent.ErrTooLarge), errors.Is(err, messagecontent.ErrUnreadable),
		errors.Is(err, messagecontent.ErrTooManyParts):
		return httpapi.NewFailure(err, http.StatusBadGateway, messageUnreadableType, "Message can't be shown", "This message can't be read from its mail provider.")
	case errors.Is(err, connectedaccount.ErrNeedsReconnect), errors.Is(err, connectedaccount.ErrTokenUnreadable):
		return httpapi.NewProblem(http.StatusConflict, accountNeedsReconnectType, "Account needs reconnecting", "The message's account no longer opens. Reconnect it to load the message.")
	// The provider budget ran out in a step of amplop's own, not in a call to
	// the provider.
	case errors.Is(err, provider.ErrOwnStepOutOfTime):
		return httpapi.ServiceBusy(err)
	// The member left while Google was asked for a new access token, which is
	// no failure of Google's. Without [connectedaccount.ErrRefreshFailed]
	// around it, the kit logs the cancellation as a client that left.
	case errors.Is(err, connectedaccount.ErrRefreshFailed) && errors.Is(err, context.Canceled):
		return fmt.Errorf("refresh access token: %w", context.Canceled)
	// [provider.ErrAccessTokenRefused] means that a new token was handed
	// out since ([connectedaccount.Service.AfterRefusal]).
	case errors.Is(err, provider.ErrBusy), errors.Is(err, provider.ErrAccessTokenRefused),
		errors.Is(err, connectedaccount.ErrRefreshFailed), errors.Is(err, connectedaccount.ErrCredentialChanged):
		return huma.ErrorWithHeaders(mailProviderBusyProblem(err), http.Header{httpapi.RetryAfterHeader: {httpapi.RetryAfterSeconds(providerBusyRetry)}})
	default:
		return err
	}
}

// mailProviderBusyProblem returns the 503 for a mail provider that refuses
// requests for now; [messageContentProblem] adds its Retry-After.
func mailProviderBusyProblem(cause error) *httpapi.Problem {
	return httpapi.NewFailure(cause, http.StatusServiceUnavailable, mailProviderBusyType, "Mail provider busy", "The message's mail provider is not answering right now. Try again shortly.")
}

// messageContentResponses returns the problem responses of an operation
// that reads a message's content, fetching it from its provider first
// when it is not stored, with notFound as the 404's example.
func messageContentResponses(api *httpapi.API, notFound error) map[string]*huma.Response {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict, http.StatusBadGateway, http.StatusServiceUnavailable)
	examples := map[int]struct {
		description string
		example     error
	}{
		http.StatusNotFound:           {"The signed-in account has no such message, or its mail provider no longer has it.", messageContentProblem(notFound)},
		http.StatusBadGateway:         {"The mail provider's answer is too large or cannot be read; asking again gives the same.", messageContentProblem(messagecontent.ErrUnreadable)},
		http.StatusServiceUnavailable: {"The mail provider refuses requests for now, or took too long.", mailProviderBusyProblem(provider.ErrBusy)},
	}
	for status, example := range examples {
		response := responses[strconv.Itoa(status)]
		response.Description = example.description
		response.Content[httpapi.ProblemContentType].Example = example.example
	}

	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "The message's account needs reconnecting before its content can be fetched, or no Google client is configured to fetch it with. Content already stored needs neither."
	conflict.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"needsReconnect":     {Value: messageContentProblem(connectedaccount.ErrNeedsReconnect)},
		"gmailNotConfigured": {Value: messageContentProblem(provider.ErrNotConfigured)},
	}
	return responses
}

// partPlace is a part's place in its message, as a path segment: 0 for the
// top part, then each index on the way down, e.g. 0.1.2.
type partPlace string

// Schema returns the schema of a place in a tree of at most
// [messagecontent.MaxParts] parts. It implements [huma.SchemaProvider].
func (partPlace) Schema(huma.Registry) *huma.Schema {
	// The deepest part is under every other: 0, then .0 at each level.
	maxLength := 2*messagecontent.MaxParts - 1
	// No index passes the last part's, which has three digits.
	return &huma.Schema{Type: huma.TypeString, MaxLength: &maxLength, Pattern: `^0(\.(0|[1-9][0-9]{0,2}))*$`}
}

// partPathText returns path as a [partPlace].
func partPathText(path []int) string {
	var text strings.Builder
	text.WriteString("0")
	for _, i := range path {
		text.WriteString(".")
		text.WriteString(strconv.Itoa(i))
	}
	return text.String()
}

// parsePartPath returns the path place names, as [partPlace]'s pattern
// allows it.
func parsePartPath(place partPlace) []int {
	path := []int{}
	for _, index := range strings.Split(string(place), ".")[1:] {
		// The pattern allows at most three digits.
		i, _ := strconv.Atoi(index)
		path = append(path, i)
	}
	return path
}

// messageURLs builds the URLs of one message's content.
type messageURLs struct {
	id uuid.UUID
}

func (u messageURLs) base() string {
	return httpapi.Prefix + messagesPath + "/" + u.id.String()
}

// body returns the URL of the HTML body at path.
func (u messageURLs) body(path []int, remote messagecontent.Remote) string {
	url := u.base() + "/bodies/" + partPathText(path)
	if remote == messagecontent.RemoteAllowed {
		url += "?remote=" + remoteAllowed
	}
	return url
}

// part returns the URL of the part at path.
func (u messageURLs) part(path []int) string {
	return u.base() + "/parts/" + partPathText(path)
}
