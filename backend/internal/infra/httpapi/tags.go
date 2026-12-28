package httpapi

import "github.com/danielgtaylor/huma/v2"

// Each operation lists one of these tags, which the API reference groups it
// under.
const (
	TagRedirects = "Redirects"
	tagHealth    = "Health"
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

// addClosingTags adds the kit's own tags, after the tags each area's
// Register added.
func (a *API) addClosingTags() {
	a.addTag(TagRedirects, "Addresses another site sends the browser to, e.g. Google after its consent page. Clients never call them; the web app's generated client leaves them out.")
	a.addTag(tagHealth, "Whether the process answers requests, and whether it is ready for them.")
}
