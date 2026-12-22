package connectedaccount

import (
	"context"

	"amplop/internal/util/sensitive"
)

// Connector reaches the provider's side of connected accounts: its consent
// page, its token endpoint, and the one mailbox read that checks a grant.
type Connector interface {
	// Configured reports whether the connector has the credentials it needs,
	// i.e. an administrator set up its client.
	Configured() bool

	// AuthCodeURL returns the consent page address for state, with a PKCE
	// challenge for verifier.
	AuthCodeURL(state, verifier sensitive.Text) string

	// Exchange trades code and its verifier for a grant, whose Identity
	// always has a subject and an email. It returns an error when the
	// provider refuses the code or its ID token fails a check.
	Exchange(ctx context.Context, code, verifier sensitive.Text) (Grant, error)

	// Profile returns the mailbox accessToken reaches. It returns an error
	// wrapping [ErrNoGmail] when the account has none.
	Profile(ctx context.Context, accessToken AccessToken) (Profile, error)

	// Refresh trades refreshToken for an access token. It returns an error
	// wrapping [ErrRefreshRefused] when the provider refuses refreshToken.
	Refresh(ctx context.Context, refreshToken sensitive.Text) (Renewal, error)

	// Revoke ends refreshToken's grant at the provider. A token the provider
	// no longer knows counts as revoked.
	Revoke(ctx context.Context, refreshToken sensitive.Text) error
}
