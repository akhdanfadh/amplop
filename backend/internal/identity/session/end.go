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
func (s *Service) End(ctx context.Context, current Authenticated, id uuid.UUID) error {
	// 1. Refuse an empty Authenticated value, which Go permits, before
	// storage.
	userID := current.Identity.User.ID
	if current.Session == (Reference{}) || userID.IsZero() {
		return ErrUnauthenticated
	}

	// 2. Refuse the current session, which ends by signing out: that also
	// clears its cookie.
	if id == current.Session.ID() {
		return ErrCurrentSession
	}

	// 3. Delete the session. An expired one had ended already: its row goes,
	// and the caller is told it was not found, as for a missing one.
	state, err := s.storage.DeleteUserSession(ctx, userID, id)
	if err != nil {
		return err
	}
	if _, err := checkSession(state, s.now); err != nil {
		return ErrNotFound
	}
	return nil
}

// EndOthers ends every session of the user except the current one.
// It returns how many of them were still live; expired rows go uncounted.
func (s *Service) EndOthers(ctx context.Context, current Authenticated) (int, error) {
	// 1. Refuse an empty Authenticated value, which Go permits, before
	// storage.
	userID := current.Identity.User.ID
	if current.Session == (Reference{}) || userID.IsZero() {
		return 0, ErrUnauthenticated
	}

	// 2. Delete the other sessions, if the current one is still live under
	// the lock.
	deleted, err := s.storage.DeleteUserOtherSessions(ctx, userID, current.Session.hash, func(state State) error {
		// Current's earlier check can become stale: a session that expired
		// since then must not end the others.
		if _, err := checkSession(state, s.now); err != nil {
			return ErrUnauthenticated
		}
		return nil
	})
	// The current session was ended since Current checked it.
	if errors.Is(err, ErrNotFound) {
		return 0, ErrUnauthenticated
	}
	if err != nil {
		return 0, err
	}
	ended := 0
	for _, state := range deleted {
		if _, err := checkSession(state, s.now); err == nil {
			ended++
		}
	}
	return ended, nil
}
