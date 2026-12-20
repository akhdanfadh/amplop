package messagecontent

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"unicode/utf8"
	"uuid"

	"amplop/internal/util/memberid"
)

// TextClip is how many bytes of a plain-text body a view gets, amplop's
// choice after Gmail, which clips a message past about 102 KB: a view stays
// quick to load and show, and the whole text remains a download.
const TextClip = 102 << 10

// PartURL returns the URL that serves the part at path of the message a
// view shows.
type PartURL func(path []int) string

// View is what a member's view of a message shows: its bodies, one after
// another, and the parts it offers as downloads, as [Choose] picks them.
type View struct {
	Bodies    []Body
	Downloads []Download
	// Blocked says whether an HTML body refers to remote images that
	// [RemoteBlocked] leaves out, so the view can offer to load them.
	Blocked bool
}

// Body is one body a view shows.
type Body struct {
	Part Part
	Path []int // the part's place, as [Service.Part] takes it
	// Text is a plain-text body's text, clipped past [TextClip]; nil for
	// HTML, which the view loads by URL.
	Text    []byte
	Clipped bool // whether Text is only the start of the text
}

// Download is one part a view offers as a download.
type Download struct {
	Part Part
	Path []int // the part's place, as [Service.Part] takes it
}

// HTMLBody is an HTML body's stored content, with the policy that
// sanitizes it for its message's view but for [Policy.Remote].
type HTMLBody struct {
	Content io.ReadCloser
	Policy  Policy
}

// View returns what the view of user userID's message messageID shows,
// with partURL building its inline images' URLs. A message whose content
// is not stored, or only partly, is fetched first, as fetchMessage does.
// It returns [ErrMessageNotFound] when none of the user's accounts has the
// message, an error of fetchMessage, or a store's or storage's error.
func (s *Service) View(ctx context.Context, userID memberid.ID, messageID uuid.UUID, partURL PartURL) (View, error) {
	message, err := s.storage.MemberMessage(ctx, userID, messageID)
	if err != nil {
		return View{}, err
	}
	view, err := s.view(ctx, message, partURL)
	if !errors.Is(err, ErrNotStored) {
		return view, err
	}
	// Content the background fetch has not reached yet, e.g. older than
	// its window, or that the store lost: fetching it again restores it.
	if err := s.fetchMessage(ctx, message); err != nil {
		return View{}, err
	}
	return s.view(ctx, message, partURL)
}

// view returns what the view of message shows, from what is stored. It
// returns [ErrNotStored] when the message has no parts saved, or a body's
// content is not stored.
func (s *Service) view(ctx context.Context, message Message, partURL PartURL) (View, error) {
	root, ok, err := s.storage.MessageParts(ctx, message.AccountID, message.ID)
	if err != nil {
		return View{}, fmt.Errorf("read message parts: %w", err)
	}
	if !ok {
		return View{}, fmt.Errorf("message parts: %w", ErrNotStored)
	}
	paths := partPaths(root)
	display := Choose(root)
	policy := Policy{Inline: display.Inline, PartURL: partURL.byID(paths), Remote: RemoteBlocked}

	var view View
	var shown []string
	for _, part := range display.Bodies {
		body := Body{Part: part, Path: paths[part.ID]}
		content, err := s.open(ctx, message.AccountID, part)
		if err != nil {
			return View{}, err
		}
		if isHTML(part) {
			// The frame loads the body itself; this only learns what it
			// shows and leaves out.
			found, err := Sanitize(io.Discard, content, policy)
			content.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
			if err != nil {
				return View{}, fmt.Errorf("read part %q: %w", part.ID, err)
			}
			shown = append(shown, found.Shown...)
			view.Blocked = view.Blocked || found.Blocked
		} else {
			// One byte past the clip says whether there is more.
			text, err := io.ReadAll(io.LimitReader(content, TextClip+1))
			content.Close() //nolint:errcheck // Only read from: a failed close loses nothing.
			if err != nil {
				return View{}, fmt.Errorf("read part %q: %w", part.ID, err)
			}
			body.Text, body.Clipped = clip(text)
		}
		view.Bodies = append(view.Bodies, body)
	}
	for _, part := range display.Downloads(shown) {
		view.Downloads = append(view.Downloads, Download{Part: part, Path: paths[part.ID]})
	}
	return view, nil
}

// Body returns the stored content of the HTML body at path of user
// userID's message messageID, with the policy that sanitizes it, whose
// inline images' URLs partURL builds. A body not stored is fetched first,
// as fetchMessage does. It returns [ErrMessageNotFound] when none of the
// user's accounts has the message, [ErrPartNotFound] when no HTML body its
// view shows is at path, an error of fetchMessage, or a store's or
// storage's error. The caller closes the content.
func (s *Service) Body(ctx context.Context, userID memberid.ID, messageID uuid.UUID, path []int, partURL PartURL) (HTMLBody, error) {
	message, err := s.storage.MemberMessage(ctx, userID, messageID)
	if err != nil {
		return HTMLBody{}, err
	}
	body, err := s.body(ctx, message, path, partURL)
	if !errors.Is(err, ErrNotStored) {
		return body, err
	}
	// As in [Service.View].
	if err := s.fetchMessage(ctx, message); err != nil {
		return HTMLBody{}, err
	}
	return s.body(ctx, message, path, partURL)
}

// body returns the stored HTML body at path of message. It returns
// [ErrNotStored] when the message has no parts saved, or the body's
// content is not stored.
func (s *Service) body(ctx context.Context, message Message, path []int, partURL PartURL) (HTMLBody, error) {
	root, ok, err := s.storage.MessageParts(ctx, message.AccountID, message.ID)
	if err != nil {
		return HTMLBody{}, fmt.Errorf("read message parts: %w", err)
	}
	if !ok {
		return HTMLBody{}, fmt.Errorf("message parts: %w", ErrNotStored)
	}
	part, found := partAt(root, path)
	display := Choose(root)
	// Only a body the view shows is served as a document: any other part,
	// e.g. HTML sent as an attachment, is a download.
	if !found || !isHTML(part) || !inView(root, display.Bodies, part, path) {
		return HTMLBody{}, ErrPartNotFound
	}
	content, err := s.open(ctx, message.AccountID, part)
	if err != nil {
		return HTMLBody{}, err
	}
	policy := Policy{Inline: display.Inline, PartURL: partURL.byID(partPaths(root))}
	return HTMLBody{Content: content, Policy: policy}, nil
}

// Part returns the part at path of user userID's message messageID, and
// its stored content: a text part's in UTF-8, any other's as received. A
// part not stored yet, e.g. an attachment on its first download, is
// fetched first, as fetchPart does. It returns [ErrMessageNotFound] when
// none of the user's accounts has the message, [ErrPartNotFound] when the
// message's view neither shows nor offers a part at path, an error of
// fetchPart, or a store's or storage's error. The caller closes the
// content.
//
// DESIGN: The content is read without ctx's deadline, so a large download
// to a slow client outlasts the time a request has for its work; the
// store bounds a read, and closing the content stops it. Fetching keeps
// ctx's deadline.
func (s *Service) Part(ctx context.Context, userID memberid.ID, messageID uuid.UUID, path []int) (Part, io.ReadCloser, error) {
	message, err := s.storage.MemberMessage(ctx, userID, messageID)
	if err != nil {
		return Part{}, nil, err
	}
	root, ok, err := s.storage.MessageParts(ctx, message.AccountID, message.ID)
	if err != nil {
		return Part{}, nil, fmt.Errorf("read message parts: %w", err)
	}
	part, found := partAt(root, path)
	// A part URL comes from a view, which saved the parts; only the parts
	// it shows or offers are served.
	display := Choose(root)
	if !ok || !found || !inView(root, slices.Concat(display.Bodies, display.Attachments, display.Inline), part, path) {
		return Part{}, nil, ErrPartNotFound
	}

	read := context.WithoutCancel(ctx)
	content, err := s.open(read, message.AccountID, part)
	if !errors.Is(err, ErrNotStored) {
		return part, content, err
	}
	// Not stored yet, or the store lost it: fetching stores it again.
	part, err = s.fetchPart(ctx, message, path, part)
	if err != nil {
		return Part{}, nil, err
	}
	content, err = s.open(read, message.AccountID, part)
	return part, content, err
}

// open returns the stored content of part, of account accountID's
// message, or [ErrNotStored] when it has none.
func (s *Service) open(ctx context.Context, accountID int64, part Part) (io.ReadCloser, error) {
	if part.BlobID == uuid.Nil() {
		return nil, fmt.Errorf("part %q: %w", part.ID, ErrNotStored)
	}
	content, err := s.store.Get(ctx, Ref{Account: accountID, ID: part.BlobID})
	if err != nil {
		return nil, fmt.Errorf("get part %q: %w", part.ID, err)
	}
	return content, nil
}

// byID returns a [Policy.PartURL] that builds, with u, the URL of the part
// with an ID in paths.
func (u PartURL) byID(paths map[string][]int) func(partID string) string {
	return func(partID string) string {
		return u(paths[partID])
	}
}

// partPaths returns the path of each part under root, root included, by
// part ID. Of parts that share an ID, the first in message order keeps it.
func partPaths(root Part) map[string][]int {
	paths := map[string][]int{}
	var walk func(part Part, path []int)
	walk = func(part Part, path []int) {
		if _, ok := paths[part.ID]; !ok {
			paths[part.ID] = path
		}
		for i, child := range part.Parts {
			// A copy, so siblings' paths share no array.
			walk(child, append(slices.Clone(path), i))
		}
	}
	walk(root, []int{})
	return paths
}

// inView reports whether part, at path of the message whose part tree is
// root, is one of shown, by ID, and the part with its ID that a view
// names: its first in message order.
func inView(root Part, shown []Part, part Part, path []int) bool {
	return slices.Equal(partPaths(root)[part.ID], path) &&
		slices.ContainsFunc(shown, func(other Part) bool { return other.ID == part.ID })
}

// clip returns text cut at a character boundary to at most [TextClip]
// bytes, and whether it cut.
func clip(text []byte) ([]byte, bool) {
	if len(text) <= TextClip {
		return text, false
	}
	end := TextClip
	for end > 0 && !utf8.RuneStart(text[end]) {
		end--
	}
	return text[:end], true
}
