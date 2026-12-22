package label

import (
	"context"

	"amplop/internal/mail/connectedaccount"
)

// Provider changes an account's mailboxes at its provider. Each method
// returns [ErrNameTaken], [ErrNameReserved], [ErrNameTooLong],
// [*SeparatorError], or [ErrInvalidParent] for a change the provider
// refuses, an error wrapping [provider.ErrBusy] when the provider keeps
// refusing for its limits, one wrapping [provider.ErrAccessTokenRefused]
// when it refuses the token, and any other error as a failure.
//
// DESIGN: a provider whose messages sit in one folder each, e.g. IMAP, must
// refuse deleting a folder that holds mail, so a delete never deletes a
// message, and keep each folder's ID across a rename, e.g. by MAILBOXID
// (RFC 8474), so a renamed label keeps its conversations.
type Provider interface {
	// CreateMailbox makes a mailbox of the member's named name, under the
	// mailbox parentID or at the top when parentID is empty, and returns
	// its provider ID. It refuses a name holding the separator.
	CreateMailbox(ctx context.Context, token connectedaccount.AccessToken, parentID, name string) (string, error)

	// EditMailbox names the mailbox id name and moves it under the mailbox
	// parentID, or to the top when parentID is empty. The mailboxes inside
	// it follow, keeping their own names. It refuses a name holding the
	// separator unless it is the mailbox's own name now, and returns
	// [ErrNotFound] when the provider has no mailbox id. It changes the
	// mailbox before those inside it, and checks every name it will give
	// before changing any.
	EditMailbox(ctx context.Context, token connectedaccount.AccessToken, id, parentID, name string) error

	// DeleteMailbox deletes the mailbox id and every mailbox inside it, as
	// the provider has them now, the deepest first, and never a message.
	// A mailbox already gone counts as deleted, so asking again finishes a
	// delete that stopped part way; it stops at the first failure,
	// leaving every mailbox above it.
	DeleteMailbox(ctx context.Context, token connectedaccount.AccessToken, id string) error
}
