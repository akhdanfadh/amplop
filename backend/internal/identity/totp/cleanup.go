package totp

import (
	"context"
	"time"
)

const (
	// cleanupBatch is the most rows one call of the cleanup in this file
	// deletes, so one statement stays short however many have piled up.
	cleanupBatch = 1000

	// cleanupGrace is how long after it stopped waiting a set is deleted.
	// The cleanup's clock is the worker's, and the API checks expiry with
	// its own; a worker clock running ahead by less than this cannot delete
	// a set the API would still finish.
	cleanupGrace = time.Hour
)

// DeleteExpiredWaitingCodes deletes up to one batch of backup-code sets
// that stopped waiting at least cleanupGrace ago, an enrollment's and a
// replacement's alike, which no one can finish. It returns how many it
// deleted, whether more may remain, and storage's error.
func (s *Service) DeleteExpiredWaitingCodes(ctx context.Context) (int, bool, error) {
	deleted, err := s.storage.DeleteExpiredTOTPWaitingCodes(ctx, s.now().Add(-cleanupGrace), cleanupBatch)
	if err != nil {
		return 0, false, err
	}
	// A short batch means none were left, apart from sets another
	// transaction holds, which the next run deletes.
	return deleted, deleted == cleanupBatch, nil
}
