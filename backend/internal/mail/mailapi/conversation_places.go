package mailapi

import (
	"context"
	"net/http"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
)

const placesPath = "/places"

type places struct {
	Places []placeCount `json:"places" nullable:"false" doc:"Every place of each connected account, in a stable order: the accounts oldest first, each with its views, inbox, starred, sent, all, spam, and trash, then its labels by their own names, in code point order. The web app orders them for display. Gmail's own labels, e.g. its inbox categories, are not places."`
}

func registerListPlaces(api *httpapi.API, handler conversationHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "listPlaces",
		Method:      http.MethodGet,
		Path:        placesPath,
		Summary:     "List Places",
		Tags:        []string{tagConversations},
		Description: "Lists the places of each of the signed-in account's connected accounts, its views and labels, with how many of their conversations are unread. " +
			"A label is a mailbox the member made at the provider: a Gmail label, and later an IMAP folder, shown alike. The provider's own mailboxes are places only through the views.",
	}, handler.handleListPlaces)
}

func (h conversationHandler) handleListPlaces(ctx context.Context, _ *struct{}) (*httpapi.Output[places], error) {
	memberID := httpapi.CallerFrom(ctx).MemberID
	counts, err := h.conversations.Places(ctx, memberID)
	if err != nil {
		return nil, err
	}
	return httpapi.Data(places{Places: placeCountsOf(counts)}), nil
}
