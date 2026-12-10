package mailapi

import (
	"context"
	"net/http"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/conversation"
)

// zeroInstantMessage is the input message for an instant that equals Go's
// zero time.
const zeroInstantMessage = "expected an instant other than Go's zero time"

// NOTE: Huma reads no parameter of an embedded struct whose type is
// unexported, as it skips unexported fields, so each input repeats the place
// and account.
type conversationListInput struct {
	Place    string    `query:"place" required:"true" doc:"A view, inbox, starred, sent, all, spam, or trash, or the id of one of the account's labels from List Places. all is every conversation but those only in Spam or Trash; starred is the starred ones of all."`
	Account  int64     `query:"account" minimum:"1" doc:"A connected account's id, to list only its conversations; every account's when left out."`
	Before   time.Time `query:"before" doc:"The page holds conversations dated before it: the date of the last conversation of the page before, with beforeId, or any date alone. The first page leaves both out."`
	BeforeID uuid.UUID `query:"beforeId" format:"uuid" doc:"The id of the last conversation of the page before. With before, the page also holds conversations of its date with a lower id; it needs before."`
	Limit    int       `query:"limit" minimum:"1" maximum:"100" default:"50" doc:"How many conversations to return, at most."`
}

// Resolve refuses a before that equals Go's zero time.
func (in *conversationListInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	// No conversation is dated before it, and the handler reads a zero
	// before as one left out, so it would answer with the first page. A
	// before left out reads as zero too, and is that first page.
	if u.Query().Get("before") == "" || !in.Before.IsZero() {
		return nil
	}
	return []error{&huma.ErrorDetail{Location: "query.before", Message: zeroInstantMessage}}
}

type conversationPage struct {
	Conversations []conversationRow `json:"conversations" nullable:"false" doc:"Newest first, then by id descending. Fewer than limit means the place has no more."`
}

func registerConversationList(api *httpapi.API, handler conversationHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "listConversations",
		Method:      http.MethodGet,
		Path:        conversationsPath,
		Summary:     "List Conversations",
		Tags:        []string{tagConversations},
		Description: "Lists one page of the signed-in account's conversations in a place, across its connected accounts or one of them. " +
			"A conversation is an account's messages in one provider thread; it is in a place when one of its messages is. " +
			"Messages in Spam or Trash count only there, and drafts nowhere.",
		Responses: placeResponses(api),
	}, handler.handleListConversations)
}

func (h conversationHandler) handleListConversations(ctx context.Context, in *conversationListInput) (*httpapi.Output[conversationPage], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID.Int64()
	place, err := placeOf(in.Place)
	if err != nil {
		return nil, err
	}
	query := conversation.Query{Place: place, Account: in.Account, Limit: in.Limit}

	// A date alone is the cursor with the zero id, which no id sorts below,
	// so the page holds only older dates; an id alone names no row.
	switch {
	case !in.Before.IsZero():
		query.Before = &conversation.Cursor{Date: in.Before, ID: in.BeforeID}
	case in.BeforeID != uuid.Nil():
		return nil, cursorProblem("query.before")
	}

	rows, err := h.conversations.List(ctx, memberID, query)
	if err != nil {
		return nil, placeProblem(err)
	}
	page := conversationPage{Conversations: make([]conversationRow, 0, len(rows))}
	for _, row := range rows {
		page.Conversations = append(page.Conversations, conversationRowOf(row))
	}
	return httpapi.Data(page), nil
}

// cursorProblem returns the 422 for a beforeId sent without before, at
// location.
func cursorProblem(location string) error {
	return httpapi.InvalidInput(httpapi.InputError{Location: location, Message: "Send beforeId with before."})
}

type newConversationCountInput struct {
	Place   string    `query:"place" required:"true" doc:"A view, inbox, starred, sent, all, spam, or trash, or the id of one of the account's labels from List Places. all is every conversation but those only in Spam or Trash; starred is the starred ones of all."`
	Account int64     `query:"account" minimum:"1" doc:"A connected account's id, to list only its conversations; every account's when left out."`
	After   time.Time `query:"after" required:"true" doc:"The date of the newest conversation the list shows."`
}

// Resolve refuses an after that equals Go's zero time.
func (in *newConversationCountInput) Resolve(ctx huma.Context) []error {
	u := ctx.URL()
	// Storage refuses a time never set, which would answer 500. A missing
	// after reads as zero too, but Huma reports it.
	if u.Query().Get("after") == "" || !in.After.IsZero() {
		return nil
	}
	return []error{&huma.ErrorDetail{Location: "query.after", Message: zeroInstantMessage}}
}

type newConversationCount struct {
	Count int `json:"count" minimum:"0" doc:"How many conversations of the place are dated after after: new ones, and ones a new message moved up."`
}

func registerNewConversationCount(api *httpapi.API, handler conversationHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "countNewConversations",
		Method:      http.MethodGet,
		Path:        conversationsPath + "/new-count",
		Summary:     "Count New Conversations",
		Tags:        []string{tagConversations},
		Description: "Counts a place's conversations dated after the newest one a list shows, for a list that keeps its place while new mail arrives.",
		Responses:   placeResponses(api),
	}, handler.handleCountNewConversations)
}

func (h conversationHandler) handleCountNewConversations(ctx context.Context, in *newConversationCountInput) (*httpapi.Output[newConversationCount], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID.Int64()
	place, err := placeOf(in.Place)
	if err != nil {
		return nil, err
	}
	count, err := h.conversations.CountAfter(ctx, memberID, place, in.Account, in.After)
	if err != nil {
		return nil, placeProblem(err)
	}
	return httpapi.Data(newConversationCount{Count: count}), nil
}
