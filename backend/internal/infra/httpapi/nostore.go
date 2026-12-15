package httpapi

import (
	"maps"
	"slices"

	"github.com/danielgtaylor/huma/v2"
	"github.com/gin-gonic/gin"
)

const (
	// cacheControlHeader says what a cache may do with an answer (RFC
	// 9111, section 5.2).
	cacheControlHeader = "Cache-Control"
	// noStore forbids every cache to keep the answer.
	noStore = "no-store"
	// noStoreHeaderName names the contract's shared header.
	noStoreHeaderName = "NoStore"
)

// withNoStore sets Cache-Control: no-store on every answer. The web app's
// files replace it with their own.
func withNoStore() gin.HandlerFunc {
	return func(ctx *gin.Context) {
		// An answer can hold account data, which no browser or proxy cache
		// may keep, and a 404 or 405 without the header may be cached by
		// default (RFC 9110, section 15.1). An API answer meant to be cached
		// needs an exception here, by name, and in [documentNoStore].
		ctx.Header(cacheControlHeader, noStore)
		ctx.Next()
	}
}

// documentNoStore adds the header [withNoStore] sets to doc as one shared
// header and requires it on every response, through the shared response
// for one that refers to it. Call it after the last response is added.
func documentNoStore(doc *huma.OpenAPI) {
	if doc.Components.Headers == nil {
		doc.Components.Headers = map[string]*huma.Header{}
	}
	doc.Components.Headers[noStoreHeaderName] = &huma.Header{
		Description: "No browser or proxy cache may keep the answer.",
		Required:    true,
		Schema:      &huma.Schema{Type: huma.TypeString, Enum: []any{noStore}},
	}

	responses := slices.Collect(maps.Values(doc.Components.Responses))
	for _, op := range operations(doc) {
		responses = slices.AppendSeq(responses, maps.Values(op.Responses))
	}
	for _, response := range responses {
		// A client ignores a header written beside a reference (OpenAPI
		// 3.1.1, "Reference Object"): the shared response it names has it.
		if response.Ref != "" {
			continue
		}
		if response.Headers == nil {
			response.Headers = map[string]*huma.Param{}
		}
		response.Headers[cacheControlHeader] = &huma.Param{Ref: "#/components/headers/" + noStoreHeaderName}
	}
}
