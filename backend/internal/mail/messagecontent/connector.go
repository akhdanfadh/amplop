package messagecontent

import (
	"context"
	"errors"
	"net/textproto"

	"amplop/internal/mail/connectedaccount"
)

// Errors a [Connector] returns, which end a fetch for good: fetching again
// soon gives the same answer.
var (
	// ErrGone means the provider no longer has the message, or the message
	// no such part.
	ErrGone = errors.New("messagecontent: the provider no longer has it")
	// ErrTooLarge means the provider's answer passed amplop's cap.
	ErrTooLarge = errors.New("messagecontent: the provider's answer is too large")
	// ErrUnreadable means the provider refused the request for this
	// message, or its answer could not be read, e.g. content that is not
	// the encoding it should be.
	ErrUnreadable = errors.New("messagecontent: the provider refused the message or its answer cannot be read")
)

// Connector fetches a message's content from its provider, with an access
// token for the account. Each method only reads, so a retried call
// changes nothing. Each returns [ErrGone] when the provider no longer has
// the message, [ErrTooLarge] when its answer passes amplop's cap,
// [ErrUnreadable] when it refuses the request for this message or its
// answer cannot be read, and an error wrapping
// [provider.ErrAccessTokenRefused] when it refuses the token. Any other
// error, e.g. the provider's rate limits or a network failure, may pass
// by itself.
type Connector interface {
	// Message returns account accountID's message providerID whole, as
	// [Parse] reads it, keeping the account's fetches, across calls, to
	// the provider's limits for one account.
	Message(ctx context.Context, token connectedaccount.AccessToken, accountID int64, providerID string) (Received, error)
	// PartContent returns the content of message providerID's part
	// partID, a [Part.ID], transfer encoding undone, and the charset the
	// provider converted it to, as [Received.ContentCharset], keeping the
	// account's fetches to its limits as [Connector.Message] does. It
	// returns [ErrGone] also when the message has no such part.
	PartContent(ctx context.Context, token connectedaccount.AccessToken, accountID int64, providerID, partID string) ([]byte, string, error)
}

// Received is one part of a message as a provider returns it, with its
// children: the input to [Parse]. A provider's connector fills it from its
// own types.
//
// DESIGN: Go's MIME libraries, e.g. emersion's go-message and enmime,
// read raw message bytes, while Gmail's full format arrives already
// parsed, so the Gmail connector fills this directly. A connector for raw
// mail, e.g. IMAP, would fill it with one of them. Either way, kinds and
// what to show are amplop's own rules, which neither library decides.
type Received struct {
	ID        string               // the provider's part ID, e.g. Gmail's partId "0.1"
	MediaType string               // e.g. "text/html", without parameters
	Filename  string               // the suggested file name, as the provider decodes it
	Header    textproto.MIMEHeader // the part's own header fields
	Size      int64                // the content's length, transfer encoding undone
	// Content is the part's bytes, transfer encoding undone, or nil when
	// the provider sends them in a separate request, e.g. Gmail's
	// attachmentId. An empty part has empty, not nil, content.
	Content []byte
	// ContentCharset is the charset [Received.Content] is in when the
	// provider converted it from the part's own, e.g. "utf-8" for Gmail's
	// inline text; empty when [Received.Content] is as the sender sent it,
	// in the charset its header fields declare.
	ContentCharset string
	Parts          []Received
}
