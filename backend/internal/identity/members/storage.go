package members

import (
	"context"

	"amplop/internal/util/memberid"
)

// Storage keeps accounts' status for administrators.
type Storage interface {
	// ReadMembers lists every account, oldest first.
	ReadMembers(ctx context.Context) ([]Member, error)

	// UpdateMember locks the member's account, reads it, and calls update.
	// For a change it records the audit event first, then saves the status.
	// The event has the change's time, actorID as actor, and the member as
	// target. [ActionDeactivate] saves the time and deletes the member's email
	// verification links, password reset links, and sign-in challenges, and
	// then their sessions; [ActionReactivate] clears the time. The sessions go
	// last, because they take their connect states along, which come later in
	// the lock order. All of it is one transaction. It returns the member as
	// saved. A missing member returns [account.ErrUserNotFound]. An error from
	// update rolls back and is returned unchanged.
	UpdateMember(ctx context.Context, actorID, memberID memberid.ID, update func(State) (Change, error)) (Member, error)
}
