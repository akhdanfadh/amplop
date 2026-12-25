package session

import (
	"context"
	"time"
)

const (
	// cleanupBatch is the most rows one call of a cleanup in this file
	// deletes, so one statement stays short however many have piled up.
	cleanupBatch = 1000

	// cleanupGrace is how long after expiring a session or a challenge is
	// deleted. The cleanup's clock is the worker's, and the API checks expiry
	// with its own; a worker clock running ahead by less than this cannot
	// delete a session the API still accepts.
	cleanupGrace = time.Hour
)

// DeleteExpiredSessions deletes up to one batch of sessions that expired
// at least cleanupGrace ago, by either limit, which no one can use. It
// returns how many it deleted, whether more may remain, and storage's
// error.
func (s *Service) DeleteExpiredSessions(ctx context.Context) (int, bool, error) {
	deleted, err := s.storage.DeleteExpiredSessions(ctx, expiryAt(s.now().Add(-cleanupGrace)), cleanupBatch)
	if err != nil {
		return 0, false, err
	}
	return deleted, deleted == cleanupBatch, nil
}

// DeleteExpiredChallenges deletes up to one batch of sign-in challenges
// that expired at least cleanupGrace ago, which no one can complete. It
// returns how many it deleted, whether more may remain, and storage's
// error.
func (s *Service) DeleteExpiredChallenges(ctx context.Context) (int, bool, error) {
	deleted, err := s.storage.DeleteExpiredChallenges(ctx, s.now().Add(-cleanupGrace), cleanupBatch)
	if err != nil {
		return 0, false, err
	}
	return deleted, deleted == cleanupBatch, nil
}
