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
	// For [ActionDeactivate] it saves the time and deletes the member's
	// sessions, sign-in challenges, email verification links, and password
	// reset links; for [ActionReactivate] it clears the time. Either change
	// records an audit event at the change's time, with actorID as actor and
	// the member as target, all in one transaction. It returns the member as
	// saved. A missing member returns [account.ErrUserNotFound]. An error
	// from update rolls back and is returned unchanged.
	UpdateMember(ctx context.Context, actorID, memberID memberid.ID, update func(State) (Change, error)) (Member, error)
}
