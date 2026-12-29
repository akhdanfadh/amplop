package session

import (
	"context"
	"crypto/sha256"
	"time"
	"uuid"
)

// Reference identifies a session checked by [Service.Current] and says when it
// ends, keeping its hash private. Its zero value does not identify a checked
// session.
type Reference struct {
	hash      [sha256.Size]byte
	id        uuid.UUID
	expiresAt time.Time
}

// ID returns the session's public ID, which names it to its owner and lets
// other features tie their rows to it. It is the zero UUID for a reference
// Current did not return.
func (r Reference) ID() uuid.UUID {
	return r.id
}

// ExpiresAt returns when the session ends at the latest, however much it is
// used. It is the zero time for a reference Current did not return.
func (r Reference) ExpiresAt() time.Time {
	return r.expiresAt
}

// SignOut deletes the checked session. Deleting an absent row succeeds.
func (s *Service) SignOut(ctx context.Context, ref Reference) error {
	return s.storage.DeleteSession(ctx, ref.hash)
}
