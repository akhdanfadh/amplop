package messagecontent

import (
	"context"
	"fmt"
	"iter"
	"slices"
	"time"
	"uuid"
)

const (
	// unusedAge is how old content no part names must be before
	// [Service.DeleteUnusedContent] deletes it, so a sweep never deletes
	// content whose row is still to commit; amplop's choice.
	unusedAge = 24 * time.Hour

	// unusedBatch is how much content the sweep checks with storage at
	// once, and deletes.
	unusedBatch = 1000
)

// DeleteUnusedContent deletes one batch of stored contents that no part
// names and that were last written over unusedAge ago, e.g. what a save
// that failed after storing left behind. It returns how many it deleted,
// and whether more may remain.
func (s *Service) DeleteUnusedContent(ctx context.Context) (int, bool, error) {
	listing := s.store.ListOlder(ctx, s.now().Add(-unusedAge))
	return sweep(listing, unusedBatch, func(refs []Ref) (int, error) {
		return s.deleteUnused(ctx, refs)
	})
}

// sweep hands listing's content to deleteUnused, size at a time, until a
// batch it deletes from or the listing's end. It returns how many that
// batch deleted, whether more may remain, and the first error.
//
// DESIGN: A listing comes in no set order ([Store.ListOlder]), so a sweep
// can't go on where the last one stopped: each lists from the start,
// stopping at the first batch it deletes from; unused content is rare, so
// it usually lists the store once.
func sweep(listing iter.Seq2[Ref, error], size int, deleteUnused func([]Ref) (int, error)) (int, bool, error) {
	batch := make([]Ref, 0, size)
	for ref, err := range listing {
		if err != nil {
			return 0, false, err
		}
		batch = append(batch, ref)
		if len(batch) < size {
			continue
		}
		deleted, err := deleteUnused(batch)
		if err != nil || deleted > 0 {
			return deleted, err == nil, err
		}
		batch = batch[:0]
	}
	if len(batch) == 0 {
		return 0, false, nil
	}
	deleted, err := deleteUnused(batch)
	return deleted, false, err
}

// deleteUnused deletes the content of those of refs that no part names,
// and returns how many.
func (s *Service) deleteUnused(ctx context.Context, refs []Ref) (int, error) {
	ids := make([]uuid.UUID, len(refs))
	for i, ref := range refs {
		ids[i] = ref.ID
	}
	unused, err := s.storage.UnusedBlobs(ctx, ids)
	if err != nil {
		return 0, fmt.Errorf("find unused content: %w", err)
	}
	orphans := refsWith(refs, unused)
	if len(orphans) == 0 {
		return 0, nil
	}
	if err := s.store.Delete(ctx, orphans); err != nil {
		return 0, fmt.Errorf("delete unused content: %w", err)
	}
	return len(orphans), nil
}

// refsWith returns those of refs whose ID is one of ids.
func refsWith(refs []Ref, ids []uuid.UUID) []Ref {
	var named []Ref
	for _, ref := range refs {
		if slices.Contains(ids, ref.ID) {
			named = append(named, ref)
		}
	}
	return named
}
