package mailapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/conversation"
	"amplop/internal/mail/mailsync"
	"amplop/internal/util/duration"
)

const conversationNotFoundType = httpapi.ProblemPrefix + "conversation-not-found"

// conversationReadProblem maps the errors of reading one conversation.
func conversationReadProblem(err error) error {
	if errors.Is(err, conversation.ErrNotFound) {
		return httpapi.NewProblem(http.StatusNotFound, conversationNotFoundType, "Conversation not found", "The conversation does not exist. It may have been deleted.")
	}
	return err
}

type conversationInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Conversation ID from a list."`
}

// conversationMessage is one message of a conversation, without its body.
type conversationMessage struct {
	ID       uuid.UUID     `json:"id" format:"uuid"`
	Date     time.Time     `json:"date" doc:"When the provider received it."`
	Subject  string        `json:"subject"`
	From     []mailAddress `json:"from" nullable:"false"`
	ReplyTo  []mailAddress `json:"replyTo" nullable:"false"`
	To       []mailAddress `json:"to" nullable:"false"`
	Cc       []mailAddress `json:"cc" nullable:"false"`
	Preview  string        `json:"preview" doc:"A plain-text excerpt, as the provider made it."`
	Unread   bool          `json:"unread"`
	Starred  bool          `json:"starred"`
	Spam     bool          `json:"spam" doc:"Whether it is in Spam."`
	Trash    bool          `json:"trash" doc:"Whether it is in Trash."`
	Sent     bool          `json:"sent" doc:"Whether it is in Sent: its account sent it, from its own address or an alias."`
	LabelIDs []uuid.UUID   `json:"labelIds" nullable:"false" doc:"The account's labels it is in, in a stable order, by name."`
	// Named answers, not JMAP's inReplyTo, which lists Message-IDs (RFC
	// 8621 section 4.1.3): this is the message itself.
	Answers     *uuid.UUID `json:"answers" nullable:"true" format:"uuid" doc:"The message of this conversation it answers, by its In-Reply-To header; null for none, or one this conversation does not hold."`
	Attachments bool       `json:"attachments"`
}

// TransformSchema describes attachments with [mailsync.Window].
func (conversationMessage) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["attachments"].Description = fmt.Sprintf(
		"Whether it has an attachment. amplop knows only once it has fetched the message's content: that of the last %s in the background, others when opened. False until then.",
		duration.Words(mailsync.Window))
	return s
}

type conversationDetail struct {
	Conversation conversationRow       `json:"conversation"`
	Messages     []conversationMessage `json:"messages" nullable:"false" doc:"Oldest first, drafts left out."`
	ProviderURL  *string               `json:"providerUrl" nullable:"true" format:"uri" doc:"Where the provider's own web app shows the conversation, signed in as its connected account, e.g. in Gmail; null for a provider without one. Gmail documents no such address, so it may stop working."`
}

func registerConversationRead(api *httpapi.API, handler conversationHandler) {
	responses := api.ProblemResponses(http.StatusNotFound)
	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The signed-in account has no conversation with this id."
	notFound.Content[httpapi.ProblemContentType].Example = conversationReadProblem(conversation.ErrNotFound)

	huma.Register(api.Member(), huma.Operation{
		OperationID: "getConversation",
		Method:      http.MethodGet,
		Path:        conversationsPath + "/{id}",
		Summary:     "Get Conversation",
		Tags:        []string{tagConversations},
		Description: "Returns one of the signed-in account's conversations with its messages' headers, without their bodies.",
		Responses:   responses,
	}, handler.handleGetConversation)
}

func (h conversationHandler) handleGetConversation(ctx context.Context, in *conversationInput) (*httpapi.Output[conversationDetail], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	read, err := h.conversations.Get(ctx, memberID, in.ID)
	if err != nil {
		return nil, conversationReadProblem(err)
	}
	detail := conversationDetail{Conversation: conversationRowOf(read.Conversation), Messages: make([]conversationMessage, 0, len(read.Messages))}
	if read.ProviderURL != "" {
		detail.ProviderURL = &read.ProviderURL
	}
	for _, m := range read.Messages {
		var answers *uuid.UUID
		if m.Answers != uuid.Nil() {
			answers = &m.Answers
		}
		detail.Messages = append(detail.Messages, conversationMessage{
			ID:          m.ID,
			Date:        m.Date,
			Subject:     m.Subject,
			From:        mailAddressesOf(m.From),
			ReplyTo:     mailAddressesOf(m.ReplyTo),
			To:          mailAddressesOf(m.To),
			Cc:          mailAddressesOf(m.CC),
			Preview:     m.Preview,
			Unread:      !m.Seen,
			Starred:     m.Flagged,
			Spam:        m.InSpam(),
			Trash:       m.InTrash(),
			Sent:        m.InSent(),
			LabelIDs:    m.LabelIDs(),
			Answers:     answers,
			Attachments: m.Attachments,
		})
	}
	return httpapi.Data(detail), nil
}
