package mailapi

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/messagecontent"
)

// bodyContentType is a message body's type: [messagecontent.Sanitize]
// writes UTF-8 and names no charset in the document.
const bodyContentType = "text/html; charset=utf-8"

// The Content-Security-Policy of a message body, the second layer behind
// [messagecontent.Sanitize]: scripts, forms, frames, fonts, and remote
// images the sanitizer missed are still refused.
const (
	// Repeats the message view's iframe sandbox, so a body opened on its
	// own runs no script either. Without allow-scripts, nothing in the
	// body runs; allow-same-origin keeps its origin, so its inline images
	// load with the session cookie and the view can measure its height;
	// links open in a new tab, outside the sandbox.
	bodySandbox = "sandbox allow-same-origin allow-popups allow-popups-to-escape-sandbox"
	// Nothing loads but what the policy names, and only amplop may frame
	// the body. The body's own CSS, in <style> and style attributes,
	// applies; @import is a load and stays refused.
	bodyPolicy = bodySandbox + "; default-src 'none'; style-src 'unsafe-inline'; " +
		"form-action 'none'; base-uri 'none'; frame-ancestors 'self'"
	// Inline images are part URLs on amplop's own origin. 'self' also
	// matches other API paths; the kit's fetch destination check refuses
	// those as images.
	bodyImagesBlocked = "; img-src 'self'"
	// Remote images are the http and https URLs the sanitizer kept.
	bodyImagesAllowed = "; img-src 'self' http: https:"
)

// messageBody returns the response that sends html, a stored HTML part, as the
// sanitized document the message view shows in its iframe, under policy. It
// returns the error that stopped reading html. The operation that returns it
// lists [httpapi.FetchDestIframe] under [httpapi.FetchDestKey].
//
// DESIGN: the body has a URL of its own rather than the iframe's srcdoc: a
// srcdoc document takes the web app's policy, which refuses the message's
// CSS, while a response brings its own. The whole copy is sanitized before
// the answer starts, so a store that fails midway gets an error answer, which
// the view shows as a failure, rather than a message cut short that reads as
// complete; the copy is about the size of the stored HTML.
func messageBody(html io.Reader, policy messagecontent.Policy) (*huma.StreamResponse, error) {
	var body bytes.Buffer
	if _, err := messagecontent.Sanitize(&body, html, policy); err != nil {
		return nil, err
	}
	images := bodyImagesBlocked
	if policy.Remote == messagecontent.RemoteAllowed {
		images = bodyImagesAllowed
	}
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		ctx.SetHeader("Content-Type", bodyContentType)
		ctx.SetHeader("Content-Security-Policy", bodyPolicy+images)
		// Replaces the DENY of [withSecurityHeaders]: the web app frames the
		// body. frame-ancestors says the same to browsers with CSP Level 2.
		ctx.SetHeader("X-Frame-Options", "SAMEORIGIN")
		ctx.SetStatus(http.StatusOK)
		// A failed write means the browser left; there is no one to tell.
		_, _ = ctx.BodyWriter().Write(body.Bytes())
	}}, nil
}

// remoteAllowed is the remote query value that loads remote images.
const remoteAllowed = "allowed"

type messageBodyInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Message ID from a conversation."`
	// As in [messagePartInput.Part].
	Part   string `path:"part" maxLength:"1999" pattern:"^0(\\.(0|[1-9][0-9]{0,2}))*$" doc:"The body's partId from the message's content."`
	Remote string `query:"remote" enum:"blocked,allowed" default:"blocked" doc:"allowed loads the remote images the body refers to, telling their sender the message was read; blocked leaves them out."`
}

func registerMessageBodyRead(api *httpapi.API, handler messageContentHandler) {
	responses := messageContentResponses(api, messagecontent.ErrPartNotFound)
	responses["200"] = &huma.Response{
		Description: "The body as an HTML document, sanitized: no script, form, or frame, and only the images allowed. Its Content-Security-Policy refuses anything else.",
		Content:     map[string]*huma.MediaType{"text/html": {Schema: &huma.Schema{Type: huma.TypeString}}},
	}
	huma.Register(api.Member(), huma.Operation{
		OperationID: "getMessageBody",
		Method:      http.MethodGet,
		Path:        messagesPath + "/{id}/bodies/{part}",
		Summary:     "Get Message Body",
		Tags:        []string{tagMessages},
		Description: "Returns an HTML body of one of the signed-in account's messages as a document for a frame on amplop's own pages; its url in the message's content names it. " +
			"Only a frame loads it.",
		Metadata: map[string]any{
			httpapi.FetchDestKey: []string{httpapi.FetchDestIframe},
		},
		Responses: responses,
	}, handler.handleGetMessageBody)
}

func (h messageContentHandler) handleGetMessageBody(ctx context.Context, in *messageBodyInput) (*huma.StreamResponse, error) {
	memberID := httpapi.CallerFrom(ctx).MemberID.Int64()
	urls := messageURLs{id: in.ID}
	body, err := h.contents.Body(ctx, memberID, in.ID, parsePartPath(in.Part), urls.part)
	if err != nil {
		return nil, messageContentProblem(err)
	}
	defer body.Content.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	policy := body.Policy
	policy.Remote = messagecontent.RemoteBlocked
	if in.Remote == remoteAllowed {
		policy.Remote = messagecontent.RemoteAllowed
	}
	return messageBody(body.Content, policy)
}
