package mailsync

import (
	"context"

	"amplop/internal/mail/connectedaccount"
)

// Connector reads an account's mail at its provider, with an access token
// for the account. Every method only reads, so a retried call changes
// nothing. Each returns an error wrapping [provider.ErrBusy] or
// [provider.ErrAccessTokenRefused] for what those mean, and one naming only
// the provider's status and reason code for any other refusal.
//
// DESIGN: A position is the provider's own text, which only its connector
// reads, e.g. Gmail's history ID. Synchronization only stores it and passes
// it back, so the interface names no provider's kind of position.
type Connector interface {
	// Mailboxes returns all of the account's mailboxes.
	Mailboxes(ctx context.Context, token connectedaccount.AccessToken) ([]Mailbox, error)
	// Position returns where the account stands now, which a poll asks for
	// changes since, as [SyncState.Position].
	Position(ctx context.Context, token connectedaccount.AccessToken) (string, error)
	// ListMessages returns one page of the account's messages that query
	// asks for.
	ListMessages(ctx context.Context, token connectedaccount.AccessToken, query ListQuery) (MessagePage, error)
	// Messages returns the metadata of accountID's messages with
	// providerIDs, keeping the account's fetches, across calls, to the
	// provider's limits for one account.
	Messages(ctx context.Context, token connectedaccount.AccessToken, accountID int64, providerIDs []string) (Fetched, error)
	// Changes returns one page of what changed since position, the
	// [ChangePage.Position] of an earlier poll or a full sync's
	// [Connector.Position], reduced to what to fetch, where updated messages
	// stand, and what to delete; the order within the page is not kept, so pages
	// are applied in order. pageToken is the [ChangePage.NextPageToken] of the
	// page before; empty for the first. It returns [ErrPositionExpired] when the
	// provider no longer keeps changes that old, or position cannot be read.
	Changes(ctx context.Context, token connectedaccount.AccessToken, position string, pageToken string) (ChangePage, error)
}
