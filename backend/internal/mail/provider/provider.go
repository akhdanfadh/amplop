// Package provider holds what the mail features share about a mail
// provider: its name, the error for one with no client set up, the
// failures every connector reports the same way, and, for a member's
// request, the time budget a feature may give its calls to the provider
// and the context that lets a change the request started at the provider
// finish when its client leaves.
//
// DESIGN: the package imports no feature, so every mail feature and every
// mail provider's connector can import it. What a connector must do for
// one feature is that feature's own Connector interface, since those
// return the features' types (README.md, "One interface for everything,
// rejected").
package provider

import "errors"

// Name names a mail provider, the service a connected account's mailbox
// is kept at.
type Name string

// Gmail is a Google account's Gmail, reached through the Gmail API.
const Gmail Name = "gmail"

// ErrNotConfigured means amplop has no credentials for the provider, i.e.
// no administrator set up its client, so no account of it can be connected
// or used.
var ErrNotConfigured = errors.New("provider not configured")

// Errors a call to a saved account's mailbox may return, whichever
// feature makes it. Each comes wrapped, so a caller compares with
// [errors.Is].
var (
	// ErrBusy means the provider cannot serve the call for now: it
	// refused for its rate limits or failed, past any retries, it asked
	// to wait longer than a retry waits, amplop's daily quota there is
	// used up, or the account's share of its quota is spent and no request
	// was sent. [BusyIfSpent] also wraps it when a call took longer than
	// the provider budget gives it. The calls of a send never wrap it:
	// they return the provider's error at once (README.md, "What holds for
	// every connector"). Trying later may succeed.
	ErrBusy = errors.New("provider is rate limiting or unavailable")
	// ErrAccessTokenRefused means the provider refused the access token a
	// call carried, e.g. Gmail's 401 once the member removed amplop's
	// access at Google. What the connector and the caller then do is in
	// README.md, "What holds for every connector".
	ErrAccessTokenRefused = errors.New("provider refused the access token")
)
