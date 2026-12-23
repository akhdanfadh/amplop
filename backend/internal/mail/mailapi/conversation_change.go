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
	"amplop/internal/mail/conversation"
	"amplop/internal/mail/provider"
	"amplop/internal/util/memberid"
)

type conversationActionInput struct {
	Body conversationActionBody
}

type conversationActionBody struct {
	Action conversation.Action `json:"action" doc:"What to do: mark read or unread, archive out of the inbox or unarchive back into it, move to Trash (out of the inbox) or out of it (back into the inbox), star or unstar, report spam (out of the inbox) or not spam (back into it). star and unread mark a conversation's newest message, the newest it did not send when it has one, as the provider's own web app does. Every other action applies to every message of a conversation, as the provider's own thread action does."`
	IDs    []uuid.UUID         `json:"ids" nullable:"false" format:"uuid" minItems:"1" uniqueItems:"true" doc:"The conversations to act on, by id from a list."`
}

// TransformSchema lists action's values from [conversation.Actions], and
// limits ids with [conversation.MaxActionIDs].
func (conversationActionBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["action"].Enum = actionValues()
	maxIDs := conversation.MaxActionIDs
	s.Properties["ids"].MaxItems = &maxIDs
	return s
}

// actionValues returns every action as a schema's enum lists it.
func actionValues() []any {
	values := make([]any, 0, len(conversation.Actions))
	for _, action := range conversation.Actions {
		values = append(values, string(action))
	}
	return values
}

// refusedConversation is a conversation an action left as it was.
type refusedConversation struct {
	ID     uuid.UUID           `json:"id" format:"uuid"`
	Reason conversation.Reason `json:"reason" enum:"not-found,needs-reconnect,failed" doc:"not-found: the signed-in account has no such conversation, or the provider no longer has it. needs-reconnect: its connected account must be reconnected first. failed: the provider failed, refused, or took too long, or amplop ran out of time in a step of its own; trying again may work."`
}

type conversationActionResult struct {
	Conversations []conversationRow     `json:"conversations" nullable:"false" doc:"The conversations it changed, as the provider answered, in the order of ids. One that no longer exists is in neither list."`
	Refused       []refusedConversation `json:"refused" nullable:"false" doc:"The conversations it left as they were, in the order of ids."`
	Undo          []conversationChange  `json:"undo" nullable:"false" doc:"The changes that put each changed conversation back as it was before, as its row showed it; send them as they are to Change Conversations. Conversations needing the same change share one. A conversation it changed nothing of is in none."`
	// A pointer, so a successful count of no places is [] and only a failed
	// one is left out.
	Places *[]placeCount `json:"places,omitempty" nullable:"false" doc:"Every place with its unread count after it, as List Places answers; left out when counting failed."`
}

// conversationActionProblem maps the errors of applying an action.
func conversationActionProblem(err error) error {
	if errors.Is(err, provider.ErrNotConfigured) {
		return httpapi.NewProblem(http.StatusConflict, gmailNotConfiguredType, "Gmail not configured", "Conversations can't be changed until an administrator sets up a Google client.")
	}
	return err
}

func registerApplyConversationAction(api *httpapi.API, handler conversationHandler) {
	responses := api.ProblemResponses(http.StatusConflict)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No Google client is configured, so amplop can't reach Gmail."
	conflict.Content[httpapi.ProblemContentType].Example = conversationActionProblem(provider.ErrNotConfigured)

	huma.Register(api.Member(), huma.Operation{
		OperationID: "applyConversationAction",
		Method:      http.MethodPost,
		Path:        conversationsPath + "/actions",
		Summary:     "Apply Conversation Action",
		Tags:        []string{tagConversations},
		Description: "Applies one action to the signed-in account's conversations at their provider, then returns them as the provider answered. " +
			"Nothing changes in amplop that the provider did not accept: each conversation is changed or refused on its own, so one answer can hold both. " +
			"Opening a conversation does not mark it read; send read.",
		Responses: responses,
	}, handler.handleApplyConversationAction)
}

func (h conversationHandler) handleApplyConversationAction(ctx context.Context, in *conversationActionInput) (*httpapi.Output[conversationActionResult], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	applied, err := h.conversations.Apply(ctx, memberID, in.Body.Action, in.Body.IDs)
	if err != nil {
		return nil, conversationActionProblem(err)
	}
	return h.respondApplied(ctx, memberID, applied)
}

// respondApplied returns applied as userID's answer, with the unread
// counts after it, or ctx's cancellation when the client left before them.
func (h conversationHandler) respondApplied(ctx context.Context, userID memberid.ID, applied conversation.Applied) (*httpapi.Output[conversationActionResult], error) {
	result := conversationActionResult{
		Conversations: make([]conversationRow, 0, len(applied.Conversations)),
		Refused:       make([]refusedConversation, 0, len(applied.Refused)),
		Undo:          make([]conversationChange, 0, len(applied.Undo)),
	}
	for _, change := range applied.Undo {
		result.Undo = append(result.Undo, conversationChangeOf(change))
	}
	for _, row := range applied.Conversations {
		result.Conversations = append(result.Conversations, conversationRowOf(row))
	}
	for _, refused := range applied.Refused {
		result.Refused = append(result.Refused, refusedConversation(refused))
	}
	// The change is done at the provider, so a count that fails is left out
	// rather than failing the answer; the next List Places brings it.
	counts, err := h.conversations.Places(ctx, userID)
	if errors.Is(ctx.Err(), context.Canceled) {
		// The client left, which is no failure to warn of.
		return nil, ctx.Err()
	}
	if err != nil {
		h.logger.WarnContext(ctx, "place counts after a conversation change failed", "err", err)
		return httpapi.Data(result), nil
	}
	listed := placeCountsOf(counts)
	result.Places = &listed
	return httpapi.Data(result), nil
}

type conversationChangesInput struct {
	Body conversationChangesBody
}

type conversationChangesBody struct {
	Changes []conversationChange `json:"changes" nullable:"false" minItems:"1"`
}

// TransformSchema limits and describes changes with
// [conversation.MaxActionIDs].
func (conversationChangesBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	changes := s.Properties["changes"]
	maxIDs := conversation.MaxActionIDs
	changes.MaxItems = &maxIDs
	changes.Description = fmt.Sprintf(
		"The changes, each to its own conversations; together they name at most %d, each once.", conversation.MaxActionIDs)
	return s
}

// conversationChange is a change of conversations as it is: an action's
// undo, or one to send.
type conversationChange struct {
	IDs     []uuid.UUID   `json:"ids" nullable:"false" format:"uuid" minItems:"1" uniqueItems:"true" doc:"The conversations to change, by id from a list."`
	Add     []changePlace `json:"add,omitempty" nullable:"false" uniqueItems:"true" doc:"The places to add each conversation's messages to: inbox, spam, trash, or one of the member's labels in its account, by id."`
	Remove  []changePlace `json:"remove,omitempty" nullable:"false" uniqueItems:"true" doc:"The places to take each conversation's messages out of, named as in add."`
	Starred *bool         `json:"starred,omitempty" doc:"true stars each conversation's newest message, the newest it did not send when it has one, as star does; false unstars every message. Left out, the star stays as it is."`
	Unread  *bool         `json:"unread,omitempty" doc:"true marks each conversation's newest message unread, as unread does; false marks every message read. Left out, it stays as it is."`
}

// TransformSchema limits ids with [conversation.MaxActionIDs], and add and
// remove with [conversation.MaxChangePlaces].
func (conversationChange) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	maxIDs, maxPlaces := conversation.MaxActionIDs, conversation.MaxChangePlaces
	s.Properties["ids"].MaxItems = &maxIDs
	s.Properties["add"].MaxItems = &maxPlaces
	s.Properties["remove"].MaxItems = &maxPlaces
	return s
}

// changePlaceSchemaName names the contract's places a change can name.
const changePlaceSchemaName = "ChangePlace"

// changePlace is a place a [conversationChange] names: one of
// [conversation.ChangeViews], or the id of one of the member's labels.
type changePlace string

// Schema describes changePlace once, under its own name, as one of
// [conversation.ChangeViews] or a label's id, so a client learns from the
// contract which views a change can name, e.g. which lists a move can
// leave.
func (changePlace) Schema(r huma.Registry) *huma.Schema {
	if _, ok := r.Map()[changePlaceSchemaName]; !ok {
		views := make([]any, 0, len(conversation.ChangeViews))
		for _, view := range conversation.ChangeViews {
			views = append(views, string(view))
		}
		r.Map()[changePlaceSchemaName] = &huma.Schema{
			Description: "A place a change can add a conversation to or take it out of: a view, inbox, spam, or trash, or the id of one of the member's labels from List Places. The other views follow: Sent from what a conversation's account sent, All mail from Spam and Trash, Starred from the star.",
			AnyOf: []*huma.Schema{
				{Type: huma.TypeString, Enum: views},
				{Type: huma.TypeString, Format: "uuid"},
			},
		}
	}
	return &huma.Schema{Ref: "#/components/schemas/" + changePlaceSchemaName}
}

// conversationChangeOf returns change as the API sends it.
func conversationChangeOf(change conversation.Change) conversationChange {
	names := func(places []conversation.Place) []changePlace {
		texts := make([]changePlace, 0, len(places))
		for _, place := range places {
			texts = append(texts, changePlace(place.String()))
		}
		return texts
	}
	mark := func(m conversation.Mark) *bool {
		if m == conversation.MarkKept {
			return nil
		}
		set := m == conversation.MarkSet
		return &set
	}
	return conversationChange{
		IDs:     change.IDs,
		Add:     names(change.Add),
		Remove:  names(change.Remove),
		Starred: mark(change.Starred),
		Unread:  mark(change.Unread),
	}
}

// parseChanges parses body's changes, or returns a 422 naming each field
// that is not one.
func parseChanges(body conversationChangesBody) ([]conversation.Change, error) {
	var errs []httpapi.InputError
	places := func(location string, texts []changePlace) []conversation.Place {
		parsed := make([]conversation.Place, 0, len(texts))
		for j, text := range texts {
			place, err := conversation.ParsePlace(string(text))
			// A view the others decide, e.g. Sent, is no place to name:
			// the service's own rule, asked of this place alone, so the
			// error points at it.
			if err != nil || errors.Is(conversation.ValidateChange(conversation.Change{Add: []conversation.Place{place}}), conversation.ErrUnchangeablePlace) {
				errs = append(errs, httpapi.InputError{Location: fmt.Sprintf("%s[%d]", location, j), Message: "Choose inbox, spam, trash, or one of your labels."})
				continue
			}
			parsed = append(parsed, place)
		}
		return parsed
	}
	mark := func(set *bool) conversation.Mark {
		switch {
		case set == nil:
			return conversation.MarkKept
		case *set:
			return conversation.MarkSet
		default:
			return conversation.MarkCleared
		}
	}
	changes := make([]conversation.Change, 0, len(body.Changes))
	seen := make(map[uuid.UUID]bool)
	total := 0
	for i, in := range body.Changes {
		location := fmt.Sprintf("body.changes[%d]", i)
		change := conversation.Change{
			IDs:     in.IDs,
			Add:     places(location+".add", in.Add),
			Remove:  places(location+".remove", in.Remove),
			Starred: mark(in.Starred),
			Unread:  mark(in.Unread),
		}
		// An unreachable place was named above, at its item, and left out.
		switch err := conversation.ValidateChange(change); {
		case len(change.Add) < len(in.Add) || len(change.Remove) < len(in.Remove):
		case errors.Is(err, conversation.ErrEmptyChange):
			errs = append(errs, httpapi.InputError{Location: location, Message: "Change at least one place or mark."})
		case errors.Is(err, conversation.ErrPlaceTwice):
			errs = append(errs, httpapi.InputError{Location: location, Message: "Name each place once, to add or to remove."})
		}
		for _, id := range in.IDs {
			if seen[id] {
				errs = append(errs, httpapi.InputError{Location: location + ".ids", Message: "Name each conversation in one change only."})
				break
			}
			seen[id] = true
		}
		total += len(in.IDs)
		changes = append(changes, change)
	}
	if total > conversation.MaxActionIDs {
		errs = append(errs, httpapi.InputError{Location: "body.changes", Message: fmt.Sprintf("Change at most %d conversations at once.", conversation.MaxActionIDs)})
	}
	if len(errs) > 0 {
		return nil, httpapi.InvalidInput(errs...)
	}
	return changes, nil
}

// changeConversationsProblem maps the errors of applying changes.
func changeConversationsProblem(err error) error {
	if errors.Is(err, conversation.ErrLabelNotFound) {
		return placeProblem(err)
	}
	return conversationActionProblem(err)
}

func registerChangeConversations(api *httpapi.API, handler conversationHandler) {
	responses := api.ProblemResponses(http.StatusNotFound, http.StatusConflict)
	conflict := responses[strconv.Itoa(http.StatusConflict)]
	conflict.Description = "No Google client is configured, so amplop can't reach Gmail."
	conflict.Content[httpapi.ProblemContentType].Example = conversationActionProblem(provider.ErrNotConfigured)
	notFound := responses[strconv.Itoa(http.StatusNotFound)]
	notFound.Description = "A label is not one of the member's in a conversation's account, e.g. deleted since."
	notFound.Content[httpapi.ProblemContentType].Example = placeProblem(conversation.ErrLabelNotFound)

	huma.Register(api.Member(), huma.Operation{
		OperationID: "changeConversations",
		Method:      http.MethodPost,
		Path:        conversationsPath + "/changes",
		Summary:     "Change Conversations",
		Tags:        []string{tagConversations},
		Description: "Changes the signed-in account's conversations at their provider as asked, by none of the provider's own rules, e.g. an action's undo, then returns them as the provider answered, as Apply Conversation Action does. " +
			"Each change adds its conversations to places and takes them out of others: the inbox, Spam, Trash, or the member's labels; Sent, All mail, and Starred follow. " +
			"A provider whose messages sit in one folder each moves them: such a change removes one place and adds one.",
		Responses: responses,
	}, handler.handleChangeConversations)
}

func (h conversationHandler) handleChangeConversations(ctx context.Context, in *conversationChangesInput) (*httpapi.Output[conversationActionResult], error) {
	changes, err := parseChanges(in.Body)
	if err != nil {
		return nil, err
	}
	memberID := httpapi.CallerFrom(ctx).MemberID
	applied, err := h.conversations.ApplyChanges(ctx, memberID, changes)
	if err != nil {
		return nil, changeConversationsProblem(err)
	}
	return h.respondApplied(ctx, memberID, applied)
}
