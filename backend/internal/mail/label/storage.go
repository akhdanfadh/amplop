package label

import (
	"context"
	"uuid"

	"amplop/internal/util/memberid"
)

// Storage reads a member's labels. It only reads: the mailboxes are saved
// through [mailsync.Service].
type Storage interface {
	// ReadLabelAccount returns the account of userID's label id, or
	// [ErrNotFound].
	ReadLabelAccount(ctx context.Context, userID memberid.ID, id uuid.UUID) (int64, error)

	// ListLabels returns the labels of userID's account accountID, or
	// [connectedaccount.ErrNotFound] when userID has no such account.
	ListLabels(ctx context.Context, userID memberid.ID, accountID int64) ([]Label, error)
}
