package mailapi

import (
	"context"
	"fmt"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/outgoingmessage"
)

type outgoingMessages struct {
	Messages []outgoingMessageSummary `json:"messages" nullable:"false"`
}

// TransformSchema describes messages with [outgoingmessage.MaxListed].
func (outgoingMessages) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["messages"].Description = fmt.Sprintf(
		"At most %d: the outstanding ones first, then the rest, each newest first.", outgoingmessage.MaxListed)
	return s
}

func registerListOutgoingMessages(api *httpapi.API, handler outgoingMessageHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "listOutgoingMessages",
		Method:      http.MethodGet,
		Path:        outgoingMessagesPath,
		Summary:     "List Outgoing Messages",
		Tags:        []string{tagOutgoingMessages},
		Description: fmt.Sprintf("Lists at most %d messages the signed-in account sent from amplop, without their bodies, including those that failed or whose outcome is unknown: the outstanding ones first, so newer finished ones never push one out, then the rest, each newest first; past %d outstanding, the oldest of those are left out.",
			outgoingmessage.MaxListed, outgoingmessage.MaxListed),
	}, handler.handleListOutgoingMessages)
}

func (h outgoingMessageHandler) handleListOutgoingMessages(ctx context.Context, _ *struct{}) (*httpapi.Output[outgoingMessages], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	messages, err := h.service.List(ctx, memberID)
	if err != nil {
		return nil, err
	}
	listed := outgoingMessages{Messages: make([]outgoingMessageSummary, 0, len(messages))}
	for _, message := range messages {
		listed.Messages = append(listed.Messages, outgoingMessageSummaryOf(message))
	}
	return httpapi.Data(listed), nil
}

func registerGetOutgoingMessage(api *httpapi.API, handler outgoingMessageHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "getOutgoingMessage",
		Method:      http.MethodGet,
		Path:        outgoingMessagesPath + "/{id}",
		Summary:     "Get Outgoing Message",
		Tags:        []string{tagOutgoingMessages},
		Description: "Returns one of the signed-in account's outgoing messages with its body and status.",
		Responses:   outgoingMessageResponses(api),
	}, handler.handleGetOutgoingMessage)
}

func (h outgoingMessageHandler) handleGetOutgoingMessage(ctx context.Context, in *outgoingMessageInput) (*httpapi.Output[outgoingMessage], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	message, err := h.service.Get(ctx, memberID, in.ID)
	if err != nil {
		return nil, outgoingMessageProblem(err)
	}
	return httpapi.Data(outgoingMessageOf(message)), nil
}
