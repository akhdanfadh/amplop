// Package mailapi registers mail's HTTP operations on the kit: connected
// accounts, conversations, labels, messages, outgoing messages and search.
package mailapi

import (
	"log/slog"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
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

// Services holds what mail's operations call. Registering an operation
// calls none of them, so a field may be nil where no request calls it,
// e.g. in a test of one feature's operations. The Gmail fields are nil
// when no Google client is configured, as each says.
type Services struct {
	// ConnectedAccounts says whether Gmail is offered, which the
	// operations of connected accounts, sync-now and the sends ask.
	ConnectedAccounts *connectedaccount.Service
	OutgoingMessages  outgoingMessageService
	Syncs             *mailsync.Service
	MessageContent    messageContentService
	Conversations     conversationService
	// ConversationActions is nil when no Google client is configured, and
	// actions then refuse with a 409.
	ConversationActions conversationActionService
	Search              searchService
	// Labels is nil when no Google client is configured, and label changes
	// then refuse with a 409.
	Labels labelService
}

// Register adds mail's operations and tags to api; logger receives what
// the operations log beside the request log.
func Register(api *httpapi.API, services Services, logger *slog.Logger) {
	addTags(api)

	// Asked once: whether Gmail is offered changes only with the settings,
	// which a restart reads. A test of another feature's operations may
	// leave the service out, and then Gmail is not offered.
	providers := offeredProviders{gmail: services.ConnectedAccounts != nil && services.ConnectedAccounts.Offers(connectedaccount.ProviderGmail)}
	registerConnectedAccounts(api, logger, services.ConnectedAccounts, providers, services.Syncs)
	registerOutgoingMessages(api, services.OutgoingMessages, providers)
	registerMessageContent(api, services.MessageContent)
	registerConversations(api, logger, services.Conversations, services.ConversationActions)
	registerSearch(api, logger, services.Search)
	registerLabels(api, services.Labels)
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
