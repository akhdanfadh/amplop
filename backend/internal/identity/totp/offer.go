package totp

import (
	"context"
	"errors"
	"uuid"

	"amplop/internal/util/memberid"
)

// ErrSessionEnded means the session a request was checked with was ended
// before its write.
var ErrSessionEnded = errors.New("session ended")

// StopOffer saves that amplop should not offer userID two-factor setup
// again, and returns the status to the session with sessionID. Setting it up
// stays possible. It returns [ErrSessionEnded] when that session was ended,
// and [account.ErrUserNotFound] when the member is missing or deactivated.
func (s *Service) StopOffer(ctx context.Context, userID memberid.ID, sessionID uuid.UUID) (Status, error) {
	record, err := s.storage.StopTOTPOffer(ctx, userID, sessionID, s.now())
	if err != nil {
		return Status{}, err
	}
	return statusOf(record, sessionID, s.now()), nil
}
