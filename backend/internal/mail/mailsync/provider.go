package mailsync

import (
	"context"

	"amplop/internal/mail/connectedaccount"
)

// Provider reads an account's mail at its provider, with an access token
// for the account. Every method only reads, so a retried call changes
// nothing. Each returns [provider.ErrBusy] when the provider kept refusing
// for its rate limits, [provider.ErrAccessTokenRefused] when it refused
// the token, and an error naming only the provider's status for any other
// refusal.
//
// DESIGN: A position is the provider's own text, which only its
// implementation reads, e.g. Gmail's history ID. Synchronization only
// stores it and passes it back, so the interface names no provider's kind
// of position.
type Provider interface {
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
	// [Provider.Position], reduced to what to fetch, where updated messages
	// stand, and what to delete; the order within the page is not kept, so pages
	// are applied in order. pageToken is the [ChangePage.NextPageToken] of the
	// page before; empty for the first. It returns [ErrPositionExpired] when the
	// provider no longer keeps changes that old, or cannot read position.
	Changes(ctx context.Context, token connectedaccount.AccessToken, position string, pageToken string) (ChangePage, error)
}
