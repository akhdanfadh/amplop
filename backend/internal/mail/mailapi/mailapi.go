// Package mailapi registers mail's HTTP operations on the kit: connected
// accounts, conversations, labels, messages, outgoing messages and search.
package mailapi

import (
	"log/slog"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/conversation"
	"amplop/internal/mail/label"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/outgoingmessage"
	"amplop/internal/mail/search"
)

// Each of mail's operations lists one of these tags, or the kit's
// [httpapi.TagRedirects], which the API reference groups it under.
const (
	tagConnectedAccounts = "Connected Accounts"
	tagOutgoingMessages  = "Outgoing Messages"
	tagMessages          = "Messages"
	tagConversations     = "Conversations"
	tagLabels            = "Labels"
)

// Register adds mail's operations and tags to api. Each feature's
// operations call its service, and registering calls none of them; logger
// receives what the operations log beside the request log.
func Register(api *httpapi.API, accounts *connectedaccount.Service, syncs *mailsync.Service,
	outgoingMessages *outgoingmessage.Service, messageContent *messagecontent.Service,
	conversations *conversation.Service, searches *search.Service, labels *label.Service,
	logger *slog.Logger) {
	addTags(api)

	registerConnectedAccounts(api, accounts, syncs, logger)
	registerOutgoingMessages(api, outgoingMessages)
	registerMessageContent(api, messageContent)
	registerConversations(api, conversations, logger)
	registerSearch(api, searches, logger)
	registerLabels(api, labels)
}

// addTags adds mail's tags, each with what its operations do, in the order
// the OpenAPI document lists them.
func addTags(api *httpapi.API) {
	api.AddTag(tagConnectedAccounts, "Connect, list, reconnect, and disconnect the signed-in account's Gmail accounts.")
	api.AddTag(tagConversations, "List and search the signed-in account's conversations by place, across its connected accounts or one of them, count them, and read one.")
	api.AddTag(tagLabels, "Create, rename, move, and delete the signed-in account's labels.")
	api.AddTag(tagMessages, "Read the signed-in account's messages: their bodies, images, and attachments.")
	api.AddTag(tagOutgoingMessages, "Send messages from the signed-in account's connected accounts, follow their status, and send a failed one again.")
}
