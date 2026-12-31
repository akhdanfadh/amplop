// Package passwordreset lets a user who forgot their password choose a new
// one by following a link amplop sends to their verified email.
package passwordreset

import (
	"crypto/sha256"
	"errors"
	"net/url"
	"time"

	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/util/passwordhash"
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
	Email     string // the user's email when the link was sent
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Service answers requests for reset links, sends the links, completes
// resets, tells users their password changed, and deletes expired links.
type Service struct {
	storage     Storage
	mail        *systememail.Service
	maintenance *maintenance.Service
	budget      *passwordhash.Budget
	publicURL   *url.URL
	now         func() time.Time
}

// New returns a [Service] that keeps its state in storage, emails through
// mail, refuses a request while maintenanceService says amplop is under
// maintenance, takes the memory to hash a password from budget, starts each
// link with publicURL, and counts limits and expiry by now.
func New(storage Storage, mail *systememail.Service, maintenanceService *maintenance.Service, budget *passwordhash.Budget, publicURL *url.URL, now func() time.Time) *Service {
	return &Service{storage: storage, mail: mail, maintenance: maintenanceService, budget: budget, publicURL: publicURL, now: now}
}
