package messagecontent

import (
	"bytes"
	"context"
	"fmt"
	"time"
	"uuid"
)

// saveLimit bounds one save, amplop's choice: well inside [unusedAge], so
// a save whose rows are slow to commit, e.g. behind a lock, does not name
// a blob the sweep deleted meanwhile. A commit that lands later still, e.g.
// after a database outage, or on a machine that slept in between, may;
// opening the message then repairs it.
const saveLimit = time.Hour

// save stores texts, the content of root's text parts as [Parse] returns
// them, then saves root as message's part tree, each of those parts naming
// its content. Parts without a [Text], e.g. attachments, are saved
// unstored. A message whose parts are saved already keeps them, and its
// content is stored again under the IDs they name, which restores content
// the store lost or can't read. It gives up after [saveLimit]. It returns
// [ErrMessageNotFound] when the account has no such message, and the
// store's or storage's error.
//
// DESIGN: The store and PostgreSQL share no transaction, so content is stored
// before the row that names it: a row never names content that was never
// stored, and a failure leaves at worst content no row names, which
// [Service.DeleteUnusedContent] deletes later. A retry before the rows
// commit stores the content again under new IDs: a job's step output may
// not hold mail, so the IDs could not be recorded before the fetch that
// tells how many there are.
func (s *Service) save(ctx context.Context, message Message, root Part, texts []Text) error {
	ctx, cancel := context.WithTimeout(ctx, saveLimit)
	defer cancel()
	byPart := make(map[string][]byte, len(texts))
	for _, text := range texts {
		byPart[text.PartID] = text.Content
	}

	// 1. Learn the IDs saved parts name, so storing again restores their
	// content rather than leaving new copies no row names.
	saved, ok, err := s.storage.MessageParts(ctx, message.AccountID, message.ID)
	if err != nil {
		return fmt.Errorf("read message parts: %w", err)
	}
	ids := map[string]uuid.UUID{}
	if ok {
		storedIDs(saved, ids)
	}

	// 2. Store the content.
	stored, err := s.storeTexts(ctx, message.AccountID, root, byPart, ids)
	if err != nil {
		return err
	}

	// 3. Save the rows naming it.
	if _, err := s.storage.SaveMessageParts(ctx, message.AccountID, message.ID, stored); err != nil {
		return fmt.Errorf("save message parts: %w", err)
	}
	return nil
}

// storeTexts stores the content in texts of part's text parts and those
// under it, by part ID, for accountID, each under its ID in ids or else a
// new one, and returns part with each of those naming its content.
func (s *Service) storeTexts(ctx context.Context, accountID int64, part Part, texts map[string][]byte, ids map[string]uuid.UUID) (Part, error) {
	if content, ok := texts[part.ID]; ok && part.Kind == KindText {
		ref := Ref{Account: accountID, ID: uuid.New()}
		if id, ok := ids[part.ID]; ok {
			ref.ID = id
		}
		if err := s.store.Put(ctx, ref, bytes.NewReader(content)); err != nil {
			return Part{}, fmt.Errorf("store part %q: %w", part.ID, err)
		}
		part.BlobID = ref.ID
	}
	if part.Parts == nil {
		return part, nil
	}
	// A copy, so the caller's tree keeps its parts unstored.
	children := make([]Part, len(part.Parts))
	for i, child := range part.Parts {
		stored, err := s.storeTexts(ctx, accountID, child, texts, ids)
		if err != nil {
			return Part{}, err
		}
		children[i] = stored
	}
	part.Parts = children
	return part, nil
}

// storedIDs adds the blob ID of part, and of each part under it, that
// is stored to ids, by part ID.
func storedIDs(part Part, ids map[string]uuid.UUID) {
	if part.BlobID != uuid.Nil() {
		ids[part.ID] = part.BlobID
	}
	for _, child := range part.Parts {
		storedIDs(child, ids)
	}
}

// savePart stores content as the content of part, the part at path of
// message, under the blob ID part names or else a new one, then names it
// in the part's row, and returns part naming the blob its row names. When
// another save named a blob first, the row keeps that one, and this
// content is left for [Service.DeleteUnusedContent]. It gives up after
// [saveLimit]. It returns [ErrMessageNotFound] when the account is gone,
// [ErrPartNotFound] when its message has no part there, and the store's or
// storage's error.
func (s *Service) savePart(ctx context.Context, message Message, path []int, part Part, content []byte) (Part, error) {
	ctx, cancel := context.WithTimeout(ctx, saveLimit)
	defer cancel()

	// 1. Store the content first, as save does.
	ref := Ref{Account: message.AccountID, ID: part.BlobID}
	if ref.ID == uuid.Nil() {
		ref.ID = uuid.New()
	}
	if err := s.store.Put(ctx, ref, bytes.NewReader(content)); err != nil {
		return Part{}, fmt.Errorf("store part %q: %w", part.ID, err)
	}

	// 2. Name it in the part's row.
	named, err := s.storage.SavePartBlob(ctx, message.AccountID, message.ID, path, ref.ID)
	if err != nil {
		return Part{}, fmt.Errorf("save part blob: %w", err)
	}
	part.BlobID = named
	return part, nil
}
