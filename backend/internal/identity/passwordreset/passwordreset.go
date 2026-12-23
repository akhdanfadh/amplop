// Package passwordreset lets a user who forgot their password choose a new
// one by following a link amplop sends to their verified email.
package passwordreset

import (
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"amplop/internal/identity/systememail"
)

// LinkLifetime is how long a reset link works.
const LinkLifetime = time.Hour

// resetPath is the web app's page that completes a reset; links carry their
// secret in its fragment.
const resetPath = "/reset-password"

var (
	// ErrLinkInvalid means a reset link is malformed, unknown, used,
	// expired, sent to an email the user no longer has, or owned by a
	// deactivated user.
	ErrLinkInvalid = errors.New("password reset link is not valid")
	// ErrEmailMismatch means a live reset link was sent to another email
	// than the one given with it.
	ErrEmailMismatch = errors.New("password reset link was sent to another email")
)

// Link is a saved reset link without its secret.
type Link struct {
	TokenHash [sha256.Size]byte
	UserID    int64
	Email     string // the user's email when the link was sent
	CreatedAt time.Time
	ExpiresAt time.Time
}

// mailer sends one message with the system email settings; a
// [systememail.Service] does.
type mailer interface {
	Send(ctx context.Context, outgoing systememail.Outgoing) (int64, error)
}
