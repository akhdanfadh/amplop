package mailapi

import (
	"context"
	"io"
	"mime"
	"net/http"
	"slices"
	"time"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/util/microtime"
)

// partSendTime is how long sending one part may take, amplop's choice: it
// replaces the server's 30-second write limit, so 25 MB, Gmail's largest
// attachment, reaches a client at about 0.7 Mbit/s, while a client that
// stalls holds its connection for at most this long.
const partSendTime = 5 * time.Minute

// inlineImageTypes are the media types the part route lets a browser show,
// as images every browser decodes and none runs: an SVG holds scripts.
var inlineImageTypes = []string{"image/png", "image/jpeg", "image/gif", "image/webp"}

// The part route's answers that a browser must not show as a page.
const (
	// Nothing in the part runs or loads, even opened in a tab.
	partPolicy = "sandbox; default-src 'none'"
	// The fallback for a media type a sender wrote that Go cannot format.
	partFallbackType = "application/octet-stream"
)

// messagePartInput names one part of a message.
//
// NOTE: Huma reads no parameter of an embedded struct whose type is
// unexported, so each input repeats the message ID.
type messagePartInput struct {
	ID   uuid.UUID `path:"id" format:"uuid" doc:"Message ID from a conversation."`
	Part partPlace `path:"part" doc:"The part's place in the message, from the message's content: 0 is the whole message, 0.1 its second part, and so on."`
}

func registerMessagePartRead(api *httpapi.API, handler messageContentHandler) {
	responses := messageContentResponses(api, messagecontent.ErrPartNotFound)
	responses["200"] = &huma.Response{
		Description: "The part's bytes, as the sender sent them; a text body's in UTF-8. PNG, JPEG, GIF, and WebP images come inline; anything else as a download a browser runs nothing of.",
		// Any type: the answer carries the part's own, as the sender wrote it.
		// A media range may name a response's content (OpenAPI 3.1,
		// https://spec.openapis.org/oas/v3.1.1.html#response-object).
		Content: map[string]*huma.MediaType{"*/*": {Schema: &huma.Schema{Type: huma.TypeString, Format: "binary"}}},
	}
	huma.Register(api.Member(), huma.Operation{
		OperationID: "getMessagePart",
		Method:      http.MethodGet,
		Path:        messagesPath + "/{id}/parts/{part}",
		Summary:     "Download Message Part",
		Tags:        []string{tagMessages},
		Description: "Returns one part of one of the signed-in account's messages: an attachment, an image its HTML shows, or a text body whole. " +
			"A part not stored yet, e.g. an attachment never downloaded, is fetched from the mail provider first.",
		Metadata: map[string]any{
			// An image in a body's frame, a part opened in a tab, and a
			// download link and the web app's own calls, which both send
			// empty (measured in Chromium 158).
			httpapi.FetchDestKey: []string{httpapi.FetchDestImage, httpapi.FetchDestDocument, httpapi.FetchDestEmpty},
		},
		Responses: responses,
	}, handler.handleGetMessagePart)
}

func (h messageContentHandler) handleGetMessagePart(ctx context.Context, in *messagePartInput) (*huma.StreamResponse, error) {
	part, content, err := h.messageContent.Part(ctx, httpapi.CallerFrom(ctx).MemberID, in.ID, parsePartPath(in.Part))
	if err != nil {
		return nil, messageContentProblem(err)
	}
	return messagePart(part, content), nil
}

// messagePart returns the response that sends content, part's stored
// content, and closes it: an image of [inlineImageTypes] to show, anything
// else to download. When reading content fails midway, it cuts the answer
// off.
func messagePart(part messagecontent.Part, content io.ReadCloser) *huma.StreamResponse {
	return &huma.StreamResponse{Body: func(ctx huma.Context) {
		defer content.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
		inline := slices.Contains(inlineImageTypes, part.MediaType)
		disposition := "attachment"
		if inline {
			disposition = "inline"
		} else {
			ctx.SetHeader("Content-Security-Policy", partPolicy)
		}
		if part.Filename != "" {
			// RFC 6266 with RFC 8187's encoding for a name beyond ASCII.
			disposition = mime.FormatMediaType(disposition, map[string]string{"filename": part.Filename})
		}
		ctx.SetHeader("Content-Type", partType(part))
		ctx.SetHeader("Content-Disposition", disposition)
		// A browser takes the type as sent, never guessing a script.
		ctx.SetHeader("X-Content-Type-Options", "nosniff")

		// A large part to a slow client outlasts the server's write limit.
		// A server without write deadlines, e.g. in tests, has nothing to
		// extend.
		httpapi.SetWriteDeadline(ctx, microtime.Now().Add(partSendTime))
		ctx.SetStatus(http.StatusOK)
		// The answer has begun, so its status can no longer change: cutting
		// it off is how a browser learns the file is incomplete, rather than
		// saving the start of it as a finished download. withRecovery hands
		// this value on to net/http, which aborts the response.
		if _, err := io.Copy(ctx.BodyWriter(), content); err != nil {
			panic(http.ErrAbortHandler)
		}
	}}
}

// partType returns the Content-Type of part's stored content: a text body
// is stored in UTF-8, any other part as received, in its declared charset.
func partType(part messagecontent.Part) string {
	params := map[string]string{}
	switch {
	case part.Kind == messagecontent.KindText:
		params["charset"] = "utf-8"
	case part.Charset != "":
		params["charset"] = part.Charset
	}
	value := mime.FormatMediaType(part.MediaType, params)
	if value == "" {
		return partFallbackType
	}
	return value
}
