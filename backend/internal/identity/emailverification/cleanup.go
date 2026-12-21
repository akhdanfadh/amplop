package emailverification

import (
	"context"
	"time"
)

const (
	// cleanupBatch is the most expired links one
	// [Service.DeleteExpiredLinks] deletes, so one statement stays short
	// however many have piled up.
	cleanupBatch = 1000

	// cleanupGrace is how long after expiring a link is deleted. The
	// cleanup's clock is the worker's, and the API checks expiry with its
	// own; a worker clock running ahead by less than this cannot delete a
	// link the API still accepts.
	cleanupGrace = time.Hour
)

// DeleteExpiredLinks deletes up to one batch of links that expired at least
// cleanupGrace ago, which no one can use. It returns how many it deleted,
// whether more may remain, and storage's error.
func (s *Service) DeleteExpiredLinks(ctx context.Context) (int, bool, error) {
	deleted, err := s.storage.DeleteExpiredEmailVerificationLinks(ctx, s.now().Add(-cleanupGrace), cleanupBatch)
	if err != nil {
		return 0, false, err
	}
	// A short batch means none were left, apart from links another
	// transaction holds, which the next run deletes.
	return deleted, deleted == cleanupBatch, nil
}
