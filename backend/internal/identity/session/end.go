package session

import (
	"context"
	"errors"
	"uuid"
)

// ErrCurrentSession means the request tried to end its own session by ID.
// Sign-out ends the current session and clears its cookie.
var ErrCurrentSession = errors.New("current session cannot be ended by ID")

// End ends one of the user's other sessions. A missing, expired, or another
// user's session returns [ErrNotFound], so the caller cannot tell them apart.
// It stops that session's next request, not one already running.
func (s *Service) End(ctx context.Context, current Authenticated, id uuid.UUID) error {
	// The current session ends by signing out, which also clears its cookie.
	if id == current.Session.ID() {
		return ErrCurrentSession
	}

	state, err := s.storage.DeleteUserSession(ctx, current.Identity.User.ID, id)
	if err != nil {
		return err
	}
	// An expired session had ended already: its row is deleted, and the
	// caller is told it was not found, as for a missing one.
	if _, err := checkSession(state, s.now); err != nil {
		return ErrNotFound
	}
	return nil
}

// EndOthers ends every session of the user except the current one.
// It returns how many of them were still live; expired rows go uncounted.
func (s *Service) EndOthers(ctx context.Context, current Authenticated) (int, error) {
	deleted, err := s.storage.DeleteUserOtherSessions(ctx, current.Identity.User.ID, current.Session.hash)
	// The current session was ended since Current checked it: an ended
	// session ends nothing.
	if errors.Is(err, ErrNotFound) {
		return 0, ErrUnauthenticated
	}
	if err != nil {
		return 0, err
	}

	// Count the live ones; expired rows were deleted too and go uncounted.
	ended := 0
	for _, state := range deleted {
		if _, err := checkSession(state, s.now); err == nil {
			ended++
		}
	}
	return ended, nil
}
