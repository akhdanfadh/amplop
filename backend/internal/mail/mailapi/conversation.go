package mailapi

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"strconv"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/conversation"
	"amplop/internal/mail/mailsync"
	"amplop/internal/util/memberid"
)

const (
	conversationsPath = "/conversations"

	labelNotFoundType = httpapi.ProblemPrefix + "label-not-found"
)

// conversationService reads the member's conversations.
type conversationService interface {
	List(ctx context.Context, userID memberid.ID, query conversation.Query) ([]conversation.Conversation, error)
	CountAfter(ctx context.Context, userID memberid.ID, place conversation.Place, account int64, after time.Time) (int, error)
	Places(ctx context.Context, userID memberid.ID) ([]conversation.PlaceCount, error)
	Get(ctx context.Context, userID memberid.ID, id uuid.UUID) (conversation.Detail, error)
}

// conversationActionService applies the member's actions and changes to
// their conversations.
type conversationActionService interface {
	Apply(ctx context.Context, userID memberid.ID, action conversation.Action, ids []uuid.UUID) (conversation.Applied, error)
	ApplyChanges(ctx context.Context, userID memberid.ID, changes []conversation.Change) (conversation.Applied, error)
}

type conversationHandler struct {
	conversations conversationService
	// actions is nil when no Google client is configured.
	actions conversationActionService
	logger  *slog.Logger
}

func registerConversations(api *httpapi.API, logger *slog.Logger, conversations conversationService, actions conversationActionService) {
	handler := conversationHandler{conversations: conversations, actions: actions, logger: logger}

	registerConversationList(api, handler)
	registerNewConversationCount(api, handler)
	registerPlaceList(api, handler)
	registerConversationRead(api, handler)
	registerConversationAction(api, handler)
	registerConversationChanges(api, handler)
}

// mailAddress is one entry of an address header.
type mailAddress struct {
	Name    string `json:"name" doc:"The display name, perhaps empty."`
	Address string `json:"address" doc:"The address; empty for an entry that is none, e.g. a group's name, which is then the name."`
}

func mailAddressesOf(addresses []mailsync.Address) []mailAddress {
	out := make([]mailAddress, 0, len(addresses))
	for _, a := range addresses {
		out = append(out, mailAddress(a))
	}
	return out
}

// conversationRow is one conversation as a list shows it. Its own fields
// are made from its shown messages: those in neither Spam nor Trash, or
// when it has none, its Spam and Trash ones; drafts never.
type conversationRow struct {
	ID           uuid.UUID     `json:"id" format:"uuid"`
	AccountID    int64         `json:"accountId" doc:"The connected account it belongs to."`
	Date         time.Time     `json:"date" doc:"When the provider received its newest shown message: one in neither Spam nor Trash, or when it has none, in Spam or Trash; drafts are never shown. Lists sort by it, newest first, then by id descending."`
	Subject      string        `json:"subject" doc:"Its oldest shown message's subject, as sent."`
	Preview      string        `json:"preview" doc:"A plain-text excerpt of its newest shown message, as the provider made it."`
	LatestFrom   []mailAddress `json:"latestFrom" nullable:"false" doc:"Its newest shown message's From, perhaps empty."`
	Participants []mailAddress `json:"participants" nullable:"false" doc:"The senders of its shown messages in date order, each address once, at most 10."`
	MessageCount int           `json:"messageCount" minimum:"1" doc:"How many shown messages it has."`
	Unread       bool          `json:"unread" doc:"Whether a shown message is unread."`
	Starred      bool          `json:"starred" doc:"Whether a shown message is starred."`
	Inbox        bool          `json:"inbox" doc:"Whether it is in the inbox."`
	Sent         bool          `json:"sent" doc:"Whether it is in Sent."`
	AllMail      bool          `json:"allMail" doc:"Whether it has a message in neither Spam nor Trash: All mail lists it, and Starred when starred."`
	Spam         bool          `json:"spam" doc:"Whether a message is in Spam."`
	Trash        bool          `json:"trash" doc:"Whether a message is in Trash."`
	LabelIDs     []uuid.UUID   `json:"labelIds" nullable:"false" doc:"The account's labels it is in, in a stable order, by name."`
}

// conversationRowOf converts c, whose own fields storage derived from its
// shown messages, as [conversation.Derive] chooses them.
func conversationRowOf(c conversation.Conversation) conversationRow {
	return conversationRow{
		ID:           c.ID,
		AccountID:    c.AccountID,
		Date:         c.LatestDate,
		Subject:      c.Subject,
		Preview:      c.Preview,
		LatestFrom:   mailAddressesOf(c.LatestFrom),
		Participants: mailAddressesOf(c.Participants),
		MessageCount: c.MessageCount,
		Unread:       c.Unread,
		Starred:      c.Flagged,
		Inbox:        c.InInbox,
		Sent:         c.InSent,
		AllMail:      c.InAllMail,
		Spam:         c.InSpam,
		Trash:        c.InTrash,
		LabelIDs:     c.LabelIDs,
	}
}

// placeMessage is the input message of a place that is neither a view nor
// a mailbox ID.
const placeMessage = "Choose a view or one of your labels."

// placeOf parses text as a place, or returns a 422 naming the place
// parameter.
func placeOf(text string) (conversation.Place, error) {
	place, err := conversation.ParsePlace(text)
	if err != nil {
		return conversation.Place{}, httpapi.InvalidInput(httpapi.InputError{Location: "query.place", Message: placeMessage})
	}
	return place, nil
}

// placeProblem maps the errors of reading a place's conversations.
func placeProblem(err error) error {
	switch {
	case errors.Is(err, conversation.ErrLabelNotFound):
		return labelNotFoundProblem()
	case errors.Is(err, conversation.ErrAccountNotFound):
		return connectedAccountProblem(connectedaccount.ErrNotFound)
	default:
		return err
	}
}

// placeResponses documents the failures of an operation on places, and
// those of more statuses.
func placeResponses(api *httpapi.API, statuses ...int) map[string]*huma.Response {
	responses := api.ProblemResponses(append([]int{http.StatusNotFound}, statuses...)...)
	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "The signed-in account has no label with the place's id, or no connected account with the account filter's id."
	// OpenAPI allows example or examples, not both (3.1, Media Type Object).
	notFound.Content[httpapi.ProblemContentType].Example = nil
	notFound.Content[httpapi.ProblemContentType].Examples = map[string]*huma.Example{
		"label":   {Value: placeProblem(conversation.ErrLabelNotFound)},
		"account": {Value: placeProblem(conversation.ErrAccountNotFound)},
	}
	return responses
}

// placeCount is one account's place with its unread count.
type placeCount struct {
	AccountID int64      `json:"accountId"`
	Place     string     `json:"place" doc:"A view's name or a label's id, as the place of List Conversations takes it."`
	Name      *string    `json:"name" nullable:"true" doc:"A label's own name under its parent, e.g. Projects for a Gmail label Work/Projects under its label Work. It keeps what the provider names the levels the member has no label for, so it can hold the provider's separator: Home/Bills with no label Home, at the top; 2026/Q4 for Work/Projects/2026/Q4 under Projects with no label Work/Projects/2026. Null for a view."`
	Parent    *uuid.UUID `json:"parent" nullable:"true" format:"uuid" doc:"The place, a label's id, that a label nests under, so no client parses a provider's names; null for a view and a label at the top."`
	Unread    int        `json:"unread" minimum:"0" doc:"How many of its conversations are unread."`
}

// placeCountsOf returns counts as List Places answers them.
func placeCountsOf(counts []conversation.PlaceCount) []placeCount {
	listed := make([]placeCount, 0, len(counts))
	for _, count := range counts {
		item := placeCount{AccountID: count.Account, Place: count.Place.String(), Unread: count.Unread}
		if count.Place.View == "" {
			name := count.Name
			item.Name = &name
		}
		if count.Parent != uuid.Nil() {
			item.Parent = &count.Parent
		}
		listed = append(listed, item)
	}
	return listed
}
