package messagecontent

import (
	"context"
	"errors"
	"io"
	"slices"
	"uuid"
)

// TextLimits bounds what [Service.Texts] reads of one message.
type TextLimits struct {
	Parts int // the most text parts it opens, one it can't read included
	Bytes int // the most bytes it reads, over all of them
}

// StoredText is the stored text of one text part of a message.
type StoredText struct {
	MediaType string // "text/plain" or "text/html"
	Content   []byte // as stored: UTF-8
}

// MessageTexts is the stored text of a message's text parts, by whether a
// view shows them, and whether a view offers a download.
type MessageTexts struct {
	// Shown is the text of the bodies a view shows, as [Choose] picks
	// them, in that order.
	Shown []StoredText
	// Hidden is the text of every other text part, in the message's order,
	// depth first: the alternatives a view does not pick, and a text part
	// a multipart/related shows only as a download.
	Hidden        []StoredText
	HasAttachment bool // as [Display.HasAttachment] says
}

// Texts returns the stored text of every text part of account accountID's
// message messageID, shown and hidden apart, within limits shared by both:
// the shown parts are read first, so the hidden ones get what they leave,
// and the last part read may be cut short. It also returns whether a view
// offers a download, from the whole part tree, whatever the limits leave.
// It returns none when the message has no parts stored, and leaves out a
// part whose content the store lacks or can't read. It never fetches from
// the provider.
func (s *Service) Texts(ctx context.Context, accountID int64, messageID uuid.UUID, limits TextLimits) (MessageTexts, error) {
	root, ok, err := s.storage.MessageParts(ctx, accountID, messageID)
	if err != nil || !ok {
		return MessageTexts{}, err
	}
	message := Message{ID: messageID, AccountID: accountID}
	display := Choose(root)
	hidden := hiddenTexts(root, display.Bodies)
	texts := MessageTexts{HasAttachment: display.HasAttachment()}

	// Shown first, so the hidden parts get what those leave.
	var read []int
	for i, part := range slices.Concat(display.Bodies, hidden) {
		most := limits.next(read)
		if most == 0 {
			break
		}
		content, err := s.text(ctx, message, part, most)
		read = append(read, len(content))
		// Content a row names but the store can't give, e.g. after a lost
		// volume: the message is still found by the rest.
		if errors.Is(err, errNoContent) {
			continue
		}
		if err != nil {
			return MessageTexts{}, err
		}
		text := StoredText{MediaType: part.MediaType, Content: content}
		if i < len(display.Bodies) {
			texts.Shown = append(texts.Shown, text)
		} else {
			texts.Hidden = append(texts.Hidden, text)
		}
	}
	return texts, nil
}

// hiddenTexts returns the text parts of root, in message order, that are
// not among shown, the bodies a view shows.
func hiddenTexts(root Part, shown []Part) []Part {
	inView := make(map[uuid.UUID]bool, len(shown))
	for _, part := range shown {
		// The blob ID tells shown from hidden: every text part with stored
		// content has its own, and one without has no text to read.
		inView[part.BlobID] = true
	}
	var hidden []Part
	for _, part := range leaves(root) {
		if part.Kind == KindText && !inView[part.BlobID] {
			hidden = append(hidden, part)
		}
	}
	return hidden
}

// next returns the most bytes the next part may give once the parts before
// it gave read, each its length, 0 for one it can't read. It returns 0
// when either limit is spent.
func (l TextLimits) next(read []int) int {
	// A sender can send hundreds of empty parts, each one more request to
	// the store, which the byte limit alone would not stop.
	if len(read) >= l.Parts {
		return 0
	}
	left := l.Bytes
	for _, length := range read {
		left -= length
	}
	return max(left, 0)
}

// text returns at most limit bytes of the stored content of part, of
// message, or errNoContent.
//
// DESIGN: unlike open, it reads no further than limit, as a text comes from
// any sender and may be far longer. So damage in a longer text can go
// unnoticed until a member opens the message, as [Store.Get] says, and
// what was read is used.
func (s *Service) text(ctx context.Context, message Message, part Part, limit int) ([]byte, error) {
	stream, err := s.store.Get(ctx, Ref{Account: message.AccountID, ID: part.BlobID})
	if err != nil {
		return nil, s.readFailure(ctx, message, part, err)
	}
	defer stream.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
	content, err := io.ReadAll(io.LimitReader(stream, int64(limit)))
	if err != nil {
		return nil, s.readFailure(ctx, message, part, err)
	}
	return content, nil
}
