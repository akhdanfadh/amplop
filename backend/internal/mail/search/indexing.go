package search

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"uuid"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/util/memberid"
)

// BatchSize is the most messages [Service.IndexMessages] reads from storage
// at a time, and the most a step of the search indexing job takes.
const BatchSize = 100

// IndexMessages makes owner's messages with ids, as many as a whole mailbox,
// in the index what storage holds now: it upserts those storage has, and
// deletes the rest, e.g. messages deleted since. The search indexing job
// calls it.
//
// DESIGN: it reads the messages when it runs rather than taking their
// documents from the change that queued it, so whichever call runs last
// writes the latest state. That holds only while one call at a time runs for
// an owner, as the search queue runs them: [Index] does not order calls that
// overlap. Nor does it order a write whose request got no answer, which could
// put an older copy back; the nightly rebuild repairs that. The cost of
// reading them then is that every change reads its messages whole, stored
// text included, e.g. marking one read.
func (s *Service) IndexMessages(ctx context.Context, owner memberid.ID, ids []uuid.UUID) error {
	var gone []uuid.UUID
	documents := func(yield func(Document, error) bool) {
		for batch := range slices.Chunk(ids, BatchSize) {
			found, err := s.documents(ctx, owner, batch)
			if err != nil {
				yield(Document{}, err)
				return
			}
			for _, id := range batch {
				document, ok := found[id]
				if !ok {
					gone = append(gone, id)
					continue
				}
				if !yield(document, nil) {
					return
				}
			}
		}
	}
	if err := s.index.Upsert(ctx, owner, documents); err != nil {
		return err
	}
	// After the upsert, which fills gone as it reads the documents.
	return s.index.Delete(ctx, owner, gone)
}

// documents returns the documents of owner's messages with ids, by ID,
// without those storage does not have.
func (s *Service) documents(ctx context.Context, owner memberid.ID, ids []uuid.UUID) (map[uuid.UUID]Document, error) {
	sources, err := s.storage.IndexSources(ctx, owner, ids)
	if err != nil {
		return nil, fmt.Errorf("read messages to index: %w", err)
	}
	documents := make(map[uuid.UUID]Document, len(sources))
	for _, source := range sources {
		// Without stored parts there is no text to read. Asking only for
		// the others saves a read of each message in a first sync, which
		// indexes them all, by their headers, before any body is stored.
		var texts messagecontent.MessageTexts
		if source.HasParts {
			// No more than BodyText reads of one field, shared by both, so
			// the store sends nothing it drops and a sender's message costs
			// no more.
			texts, err = s.content.Texts(ctx, source.AccountID, source.ID, messagecontent.TextLimits{Parts: maxParts, Bytes: maxInput})
			if err != nil {
				return nil, fmt.Errorf("read body text: %w", err)
			}
		}
		documents[source.ID] = documentOf(source, texts)
	}
	return documents, nil
}

// RemoveAccount removes every message of owner's connected account
// accountID from the index. The search account removal job calls it.
func (s *Service) RemoveAccount(ctx context.Context, owner memberid.ID, accountID int64) error {
	return s.index.DeleteAccount(ctx, owner, accountID)
}

// documentOf returns message source as the index holds it, with texts, the
// text of its stored text parts, empty until its body is stored.
func documentOf(source Source, texts messagecontent.MessageTexts) Document {
	return Document{
		ID:                 source.ID,
		ConnectedAccountID: source.AccountID,
		ThreadID:           source.ThreadID,
		InternalDate:       source.InternalDate,
		Subject:            source.Subject,
		From:               strings.Join(names(source.From), ", "),
		To:                 names(source.To),
		CC:                 names(source.CC),
		MailboxIDs:         source.MailboxIDs,
		FromAddresses:      addresses(source.From),
		BodyText:           BodyText(textParts(texts.Shown)),
		AltText:            BodyText(textParts(texts.Hidden)),
		HasAttachment:      texts.HasAttachment,
		// A message's document holds its conversation's places, which
		// storage derives again with every write to the thread and so
		// queues every message of the thread to index. amplop accepts that a
		// long thread's new reply indexes its older messages again.
		ConversationMailboxIDs: source.ConversationMailboxIDs,
		ConversationFlagged:    source.ConversationFlagged,
	}
}

// textParts returns stored texts as [BodyText] reads them.
func textParts(texts []messagecontent.StoredText) []TextPart {
	parts := make([]TextPart, 0, len(texts))
	for _, text := range texts {
		parts = append(parts, TextPart{Format: format(text.MediaType), Content: string(text.Content)})
	}
	return parts
}

// names returns each address as a reader sees it: "Name <address>", or
// the address alone when it has no name.
func names(addresses []mailsync.Address) []string {
	out := make([]string, len(addresses))
	for n, a := range addresses {
		out[n] = a.Address
		if a.Name != "" {
			out[n] = a.Name + " <" + a.Address + ">"
		}
	}
	return out
}

// addresses returns the addresses of entries, in order, leaving out an
// entry with none, e.g. a group's name.
func addresses(entries []mailsync.Address) []string {
	out := make([]string, 0, len(entries))
	for _, a := range entries {
		if a.Address != "" {
			out = append(out, a.Address)
		}
	}
	return out
}

// format returns the [TextFormat] of a text part's media type, or 0 for
// one [BodyText] does not read.
func format(mediaType string) TextFormat {
	switch mediaType {
	case "text/plain":
		return FormatPlain
	case "text/html":
		return FormatHTML
	}
	return 0
}
