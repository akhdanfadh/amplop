// Package emailverification lets a user prove control of their email
// address by following a link amplop sends to it.
package emailverification

import (
	"crypto/sha256"
	"net/url"
	"time"

	"amplop/internal/identity/systememail"
)

// LinkLifetime is how long a verification link works.
const LinkLifetime = 24 * time.Hour

// Link is a saved verification link without its secret.
type Link struct {
	TokenHash [sha256.Size]byte
	Email     string // the account's email when the link was sent
	CreatedAt time.Time
	ExpiresAt time.Time
}

// Service sends verification links, redeems them, and deletes expired ones.
type Service struct {
	storage   Storage
	mail      *systememail.Service
	publicURL *url.URL
	now       func() time.Time
}

// New returns a [Service] that keeps links in storage, emails them through
// mail, starts each link with publicURL, and counts limits and expiry by
// now.
func New(storage Storage, mail *systememail.Service, publicURL *url.URL, now func() time.Time) *Service {
	return &Service{storage: storage, mail: mail, publicURL: publicURL, now: now}
}
