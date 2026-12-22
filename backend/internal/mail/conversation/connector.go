package conversation

import (
	"context"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
)

// Connector applies actions and changes at a member's provider, and finds
// conversations in its own web app. Each method that takes an access token
// returns an error wrapping [provider.ErrAccessTokenRefused] when the
// provider refuses it.
type Connector interface {
	// Version returns the account's current change number at the
	// provider, as [mailsync.Message.Version] counts: every change made
	// after it carries a greater one. [Service.Apply] reads it before
	// its first [Connector.ChangeThread] of the account.
	Version(ctx context.Context, token connectedaccount.AccessToken) (uint64, error)

	// ChangeThread applies action to thread at the provider: to its newest
	// message, [Thread.ProviderNewestMessageID], when action is
	// [Action.OnNewest], else to every message of the thread.
	// It returns where each changed message stands after, as the provider
	// answers, with [mailsync.MessageUpdate.Version] zero when the provider
	// answers without one, and an error wrapping [ErrNotFound] when the
	// provider no longer has the thread or that message.
	ChangeThread(ctx context.Context, token connectedaccount.AccessToken, thread Thread, action Action) ([]mailsync.MessageUpdate, error)

	// ModifyThread applies modification to thread at the provider as it
	// is, by none of the provider's own rules: its mailboxes to every
	// message, and a [MarkSet] mark to the newest message,
	// [Thread.ProviderNewestMessageID], as [Action.OnNewest] does, a
	// [MarkCleared] one to every message. It returns as
	// [Connector.ChangeThread] does, except that when it applied part
	// of modification before failing, it returns the updates of that part
	// with the error, as the provider kept them.
	ModifyThread(ctx context.Context, token connectedaccount.AccessToken, thread Thread, modification Modification) ([]mailsync.MessageUpdate, error)

	// ConversationURL returns where the web app of source's provider shows
	// c, or empty for a provider it knows no web app of.
	ConversationURL(source Source, c Conversation) string
}
