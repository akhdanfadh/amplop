package registration

import (
	"context"
	"time"
)

const (
	// cleanupBatch is the most rows one [Service.DeleteExpiredLinks] or
	// [Service.DeleteOldAttempts] deletes, so one statement stays short
	// however many have piled up.
	cleanupBatch = 1000

	// cleanupGrace is how long after expiring a link, or after leaving
	// every limit's window an attempt, is deleted. The cleanup's clock is
	// the worker's, and the API checks expiry and limits with its own; a
	// worker clock running ahead by less than this cannot delete a link the
	// API still accepts or an attempt it still counts.
	cleanupGrace = time.Hour
)

// DeleteOldAttempts deletes up to one batch of attempts older than the
// longest limit's window by at least cleanupGrace, which no limit counts.
// It returns how many it deleted, whether more may remain, and storage's
// error.
func (s *Service) DeleteOldAttempts(ctx context.Context) (int, bool, error) {
	deleted, err := s.storage.DeleteOldRegistrationAttempts(ctx, s.now().Add(-attemptRetention-cleanupGrace), cleanupBatch)
	if err != nil {
		return 0, false, err
	}
	// A short batch means none were left, apart from attempts another
	// transaction holds, which the next run deletes.
	return deleted, deleted == cleanupBatch, nil
}

// DeleteExpiredLinks deletes up to one batch of links that expired at least
// cleanupGrace ago, which no one can use. It returns how many it deleted,
// whether more may remain, and storage's error.
func (s *Service) DeleteExpiredLinks(ctx context.Context) (int, bool, error) {
	deleted, err := s.storage.DeleteExpiredRegistrationLinks(ctx, s.now().Add(-cleanupGrace), cleanupBatch)
	if err != nil {
		return 0, false, err
	}
	// A short batch means none were left, apart from links another
	// transaction holds, which the next run deletes.
	return deleted, deleted == cleanupBatch, nil
}
