package mailapi

import (
	"context"
	"fmt"
	"net/http"
	"uuid"

	"github.com/danielgtaylor/huma/v2"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/util/duration"
)

// messageContent is what the view of a message shows.
type messageContent struct {
	Bodies      []shownBody         `json:"bodies" nullable:"false" doc:"Shown one after another, in message order."`
	Remote      string              `json:"remote" enum:"none,blocked" doc:"none: no HTML body refers to remote images. blocked: one does, and they are left out unless loaded from its remoteUrl."`
	Attachments []messageAttachment `json:"attachments" nullable:"false" doc:"Parts offered as downloads, in message order: files, and images the HTML does not show."`
}

type shownBody struct {
	PartID    string  `json:"partId" doc:"The part's place in the message."`
	Type      string  `json:"type" enum:"html,text"`
	URL       string  `json:"url" doc:"html: the body, sanitized, with remote images left out, for a frame. text: the whole text as a file."`
	RemoteURL *string `json:"remoteUrl" nullable:"true" doc:"html: the body with its remote images loaded. Null for text."`
	Text      *string `json:"text" nullable:"true" doc:"text: the text, its start only when clipped. Null for html."`
	Clipped   bool    `json:"clipped"`
}

// TransformSchema describes clipped with [messagecontent.TextClip].
func (shownBody) TransformSchema(_ huma.Registry, s *huma.Schema) *huma.Schema {
	s.Properties["clipped"].Description = fmt.Sprintf(
		"Whether text holds only the start of a long text, its first %d KiB; url has the rest. False for html.",
		messagecontent.TextClip>>10)
	return s
}

type messageAttachment struct {
	PartID    string `json:"partId" doc:"The part's place in the message."`
	Filename  string `json:"filename" doc:"The name the sender gave it; empty when none."`
	MediaType string `json:"mediaType" doc:"As the sender declared it, e.g. application/pdf."`
	Size      int64  `json:"size" doc:"Its size in bytes, as the provider reports it."`
	URL       string `json:"url" doc:"Downloads it."`
}

type messageInput struct {
	ID uuid.UUID `path:"id" format:"uuid" doc:"Message ID from a conversation."`
}

func registerMessageContentRead(api *httpapi.API, handler messageContentHandler) {
	huma.Register(api.Member(), huma.Operation{
		OperationID: "getMessageContent",
		Method:      http.MethodGet,
		Path:        messagesPath + "/{id}/content",
		Summary:     "Get Message Content",
		Tags:        []string{tagMessages},
		Description: "Returns what the view of one of the signed-in account's messages shows: its bodies, whether its HTML refers to remote images, and its attachments. " +
			"Content not stored yet, e.g. of a message older than the " + duration.Words(mailsync.Window) + " kept in the background, is fetched from the mail provider first, which can take a few seconds.",
		Responses: messageContentResponses(api, messagecontent.ErrMessageNotFound),
	}, handler.handleGetMessageContent)
}

func (h messageContentHandler) handleGetMessageContent(ctx context.Context, in *messageInput) (*httpapi.Output[messageContent], error) {
	urls := messageURLs{id: in.ID}
	view, err := h.messageContent.View(ctx, httpapi.CallerFrom(ctx).MemberID, in.ID, urls.part)
	if err != nil {
		return nil, messageContentProblem(err)
	}
	content := messageContent{
		Bodies:      make([]shownBody, 0, len(view.Bodies)),
		Remote:      "none",
		Attachments: make([]messageAttachment, 0, len(view.Downloads)),
	}
	if view.Blocked {
		content.Remote = "blocked"
	}
	for _, body := range view.Bodies {
		shown := shownBody{PartID: partPathText(body.Path), Type: "text", URL: urls.part(body.Path), Clipped: body.Clipped}
		if body.Text == nil {
			remote := urls.body(body.Path, messagecontent.RemoteAllowed)
			shown.Type, shown.URL, shown.RemoteURL = "html", urls.body(body.Path, messagecontent.RemoteBlocked), &remote
		} else {
			text := string(body.Text)
			shown.Text = &text
		}
		content.Bodies = append(content.Bodies, shown)
	}
	for _, download := range view.Downloads {
		content.Attachments = append(content.Attachments, messageAttachment{
			PartID:    partPathText(download.Path),
			Filename:  download.Part.Filename,
			MediaType: download.Part.MediaType,
			Size:      download.Part.Size,
			URL:       urls.part(download.Path),
		})
	}
	return httpapi.Data(content), nil
}
