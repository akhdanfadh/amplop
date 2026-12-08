package httpapi

import "github.com/danielgtaylor/huma/v2"

// Each operation lists one of these tags, which the API reference groups it
// under.
const (
	tagConnectedAccounts = "Connected Accounts"
	tagOutgoingMessages  = "Outgoing Messages"
	tagMessages          = "Messages"
	tagConversations     = "Conversations"
	tagLabels            = "Labels"
	TagRedirects         = "Redirects"
	tagHealth            = "Health"
)

// AddTag adds the tag name, with what its operations do, to the OpenAPI
// document's list, after the tags added before it. Call it before the
// first [API.Handler] or [API.OpenAPI] call: a call after it panics.
func (a *API) AddTag(name, description string) {
	a.requireOpen(name)
	a.addTag(name, description)
}

// addTag is [API.AddTag] for the closing pass.
func (a *API) addTag(name, description string) {
	doc := a.api.OpenAPI()
	doc.Tags = append(doc.Tags, &huma.Tag{Name: name, Description: description})
}

// addClosingTags adds mail's tags and the kit's own, after the tags each
// area's Register added.
func (a *API) addClosingTags() {
	a.addTag(tagConnectedAccounts, "Connect, list, reconnect, and disconnect the signed-in account's Gmail accounts.")
	a.addTag(tagConversations, "List and search the signed-in account's conversations by place, across its connected accounts or one of them, count them, and read one.")
	a.addTag(tagLabels, "Create, rename, move, and delete the signed-in account's labels.")
	a.addTag(tagMessages, "Read the signed-in account's messages: their bodies, images, and attachments.")
	a.addTag(tagOutgoingMessages, "Send messages from the signed-in account's connected accounts, follow their status, and send a failed one again.")
	a.addTag(TagRedirects, "Addresses another site sends the browser to, e.g. Google after its consent page. Clients never call them; the web app's generated client leaves them out.")
	a.addTag(tagHealth, "Whether the process answers requests.")
}
