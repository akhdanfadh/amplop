package connectedaccount

import (
	"context"
	"time"
)

const (
	// cleanupBatch is the most expired states one
	// [Service.DeleteExpiredStates] deletes, so one statement stays short
	// however many have piled up.
	cleanupBatch = 1000

	// cleanupGrace is how long after expiring a state is deleted. The
	// cleanup's clock is the worker's, and the API checks expiry with its
	// own; a worker clock running ahead by less than this cannot delete a
	// state the API still accepts.
	cleanupGrace = time.Hour
)

// DeleteExpiredStates deletes up to one batch of connect states that
// expired at least cleanupGrace ago: flows the member left at Google, whose
// states no callback took. It returns how many it deleted, whether more
// may remain, and storage's error.
func (s *Service) DeleteExpiredStates(ctx context.Context) (int, bool, error) {
	deleted, err := s.storage.DeleteExpiredConnectStates(ctx, s.now().Add(-cleanupGrace), cleanupBatch)
	if err != nil {
		return 0, false, err
	}
	// A short batch means none were left, apart from states another
	// transaction holds, which the next run deletes.
	return deleted, deleted == cleanupBatch, nil
}
