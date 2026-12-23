package mailapi

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/iotest"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/httpapi"
	"amplop/internal/mail/messagecontent"
)

// closeNoter is a store's stream that notes whether it was closed.
type closeNoter struct {
	io.Reader
	closed bool
}

func (c *closeNoter) Close() error {
	c.closed = true
	return nil
}

// partAPI adds a test operation that answers with [messagePart] of part,
// whose stored content is content.
func partAPI(part messagecontent.Part, content io.ReadCloser) *httpapi.API {
	a := httpapi.New(discard, nil, httpapi.Options{})
	huma.Register(a.Public(), huma.Operation{
		OperationID: "getTestPart",
		Method:      http.MethodGet,
		Path:        "/test-part",
	}, func(context.Context, *struct{}) (*huma.StreamResponse, error) {
		return messagePart(part, content), nil
	})
	return a
}

// Only PNG, JPEG, GIF, and WebP images come inline; anything else, an SVG
// included, is a download nothing of runs, and no part is sniffed.
func TestMessagePart(t *testing.T) {
	const bytes = "bytes"
	for name, c := range map[string]struct {
		part        messagecontent.Part
		disposition string
		policy      string
	}{
		"png":                 {messagecontent.Part{MediaType: "image/png", Filename: "logo.png"}, `inline; filename=logo.png`, ""},
		"jpeg":                {messagecontent.Part{MediaType: "image/jpeg"}, "inline", ""},
		"gif":                 {messagecontent.Part{MediaType: "image/gif"}, "inline", ""},
		"webp without a name": {messagecontent.Part{MediaType: "image/webp"}, "inline", ""},
		"svg":                 {messagecontent.Part{MediaType: "image/svg+xml", Filename: "logo.svg"}, `attachment; filename=logo.svg`, partPolicy},
		"a name beyond ASCII": {messagecontent.Part{MediaType: "application/pdf", Filename: "Café report.pdf"}, `attachment; filename*=utf-8''Caf%C3%A9%20report.pdf`, partPolicy},
		"html without a name": {messagecontent.Part{MediaType: "text/html"}, "attachment", partPolicy},
	} {
		t.Run(name, func(t *testing.T) {
			response := httptest.NewRecorder()
			content := &closeNoter{Reader: strings.NewReader(bytes)}

			partAPI(c.part, content).Handler().
				ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/v0/test-part", nil))

			require.Equal(t, http.StatusOK, response.Code, response.Body.String())
			assert.Equal(t, bytes, response.Body.String())
			assert.True(t, content.closed, "the store's stream is closed")
			header := response.Header()
			assert.Equal(t, c.part.MediaType, header.Get("Content-Type"))
			assert.Equal(t, c.disposition, header.Get("Content-Disposition"))
			assert.Equal(t, c.policy, header.Get("Content-Security-Policy"))
			assert.Equal(t, "nosniff", header.Get("X-Content-Type-Options"))
		})
	}
}

// A part whose stored content fails midway is cut off, so the browser
// reports a failed download rather than saving its start as the file.
func TestMessagePartReadError(t *testing.T) {
	content := io.MultiReader(strings.NewReader(strings.Repeat("%PDF", 1<<12)), iotest.ErrReader(io.ErrClosedPipe))
	server := httptest.NewServer(partAPI(messagecontent.Part{MediaType: "application/pdf"}, io.NopCloser(content)).Handler())
	defer server.Close()

	response, err := server.Client().Get(server.URL + "/api/v0/test-part")
	require.NoError(t, err)
	defer response.Body.Close()
	require.Equal(t, http.StatusOK, response.StatusCode)
	_, err = io.ReadAll(response.Body)

	require.ErrorIs(t, err, io.ErrUnexpectedEOF)
}

// A text body is stored in UTF-8, whatever charset its sender declared;
// any other part keeps its own.
func TestPartType(t *testing.T) {
	for name, c := range map[string]struct {
		part messagecontent.Part
		want string
	}{
		"text body":     {messagecontent.Part{MediaType: "text/plain", Charset: "iso-8859-1", Kind: messagecontent.KindText}, "text/plain; charset=utf-8"},
		"html file":     {messagecontent.Part{MediaType: "text/html", Charset: "iso-8859-1", Kind: messagecontent.KindAttachment}, "text/html; charset=iso-8859-1"},
		"no charset":    {messagecontent.Part{MediaType: "application/pdf", Kind: messagecontent.KindAttachment}, "application/pdf"},
		"no media type": {messagecontent.Part{MediaType: "a b", Kind: messagecontent.KindAttachment}, "application/octet-stream"},
	} {
		t.Run(name, func(t *testing.T) { assert.Equal(t, c.want, partType(c.part)) })
	}
}
