package search

import (
	"context"
	"fmt"
	"strings"
	"time"
	"uuid"

	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/messagecontent"
)

// BatchSize is the most messages one [Indexer.Index] call should take.
//
// DESIGN: 100 documents, each with two body fields of at most maxBodyText,
// stay under about 13 MB, far below Meilisearch's 100 MB request limit,
// and their stored text is read in one call's time.
const BatchSize = 100

// Source is what storage holds of one message for its document.
type Source struct {
	ID           uuid.UUID
	AccountID    int64
	ThreadID     string // the provider's thread ID
	InternalDate time.Time
	Subject      string
	From         []mailsync.Address
	To           []mailsync.Address
	CC           []mailsync.Address
	MailboxIDs   []uuid.UUID // amplop's IDs of the mailboxes it is in
	// ConversationMailboxIDs and ConversationFlagged are its
	// conversation's places and star, as [Document]'s fields of those
	// names hold them.
	ConversationMailboxIDs []uuid.UUID
	ConversationFlagged    bool
	// HasParts is whether content storage keeps the message's parts, so
	// its body has text to read.
	HasParts bool
}

// IndexStorage reads what documents are made of.
type IndexStorage interface {
	// IndexSources returns owner's messages among ids, in any order. An ID
	// owner has no message with, e.g. one deleted since, is left out.
	IndexSources(ctx context.Context, owner int64, ids []uuid.UUID) ([]Source, error)
}

// texts reads the stored text of a message's text parts, the ones a view
// shows apart from the rest, e.g. [messagecontent.Service].
type texts interface {
	Texts(ctx context.Context, accountID int64, messageID uuid.UUID, limits messagecontent.TextLimits) (messagecontent.MessageTexts, error)
}

// Indexer keeps a member's index in step with what storage holds.
type Indexer struct {
	index   Index
	storage IndexStorage
	texts   texts
}

// NewIndexer returns an indexer that writes to index what storage and
// texts hold.
func NewIndexer(index Index, storage IndexStorage, texts texts) *Indexer {
	return &Indexer{index: index, storage: storage, texts: texts}
}

// Index makes owner's messages with ids in the index what storage holds
// now: it upserts those storage has, and deletes the rest, e.g. messages
// deleted since. It returns [ErrNoOwner] before reading anything.
//
// DESIGN: it reads the messages when it runs rather than taking their
// documents from the change that queued it, so whichever call runs last
// writes the latest state. That holds only while one call at a time runs for
// an owner, as the search queue runs them: the index orders no writes itself.
func (x *Indexer) Index(ctx context.Context, owner int64, ids []uuid.UUID) error {
	if err := ValidateOwner(owner); err != nil {
		return err
	}
	if len(ids) == 0 {
		return nil
	}
	sources, err := x.storage.IndexSources(ctx, owner, ids)
	if err != nil {
		return fmt.Errorf("read messages to index: %w", err)
	}

	documents := make([]Document, 0, len(sources))
	found := make(map[uuid.UUID]bool, len(sources))
	for _, source := range sources {
		// Without stored parts there is no text to read. Asking only for
		// the others saves a read of each message in a first sync, which
		// indexes them all, by their headers, before any body is stored.
		var texts messagecontent.MessageTexts
		if source.HasParts {
			// No more than BodyText reads of one field, shared by both, so
			// the store sends nothing it drops and a sender's message costs
			// no more.
			texts, err = x.texts.Texts(ctx, source.AccountID, source.ID, messagecontent.TextLimits{Parts: maxParts, Bytes: maxInput})
			if err != nil {
				return fmt.Errorf("read body text: %w", err)
			}
		}
		documents = append(documents, documentOf(owner, source, texts))
		found[source.ID] = true
	}
	var gone []uuid.UUID
	for _, id := range ids {
		if !found[id] {
			gone = append(gone, id)
		}
	}

	if err := x.index.Upsert(ctx, documents); err != nil {
		return err
	}
	return x.index.Delete(ctx, owner, gone)
}

// RemoveAccount removes every message of owner's connected account
// accountID from the index. It returns [ErrNoOwner] before removing.
func (x *Indexer) RemoveAccount(ctx context.Context, owner, accountID int64) error {
	return x.index.DeleteAccount(ctx, owner, accountID)
}

// documentOf returns owner's message source as the index holds it, with
// texts, the text of its stored text parts, empty until its body is stored.
func documentOf(owner int64, source Source, texts messagecontent.MessageTexts) Document {
	return Document{
		ID:                 source.ID,
		OwnerUserID:        owner,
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
		// queues every message of the thread to index.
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
