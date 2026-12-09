// Package account owns local users and their credentials.
package account

import (
	"context"

	"amplop/internal/util/memberid"
)

// Role is an account's assigned role, separate from its current access.
type Role string

// The two roles an account can have.
const (
	RoleMember Role = "member"
	RoleAdmin  Role = "admin"
)

// User identifies a local account without exposing its credentials.
type User struct {
	ID    memberid.ID
	Email string
	Role  Role
}

// Storage keeps local users.
type Storage interface {
	// ReadCredentials finds an account by its exact email, as
	// [emailaddress.Parse] returns it.
	// A missing account returns [ErrUserNotFound].
	ReadCredentials(ctx context.Context, email string) (Credentials, error)

	// ReadUser loads current account data by ID without reading credentials.
	// A missing account returns [ErrUserNotFound].
	ReadUser(ctx context.Context, id memberid.ID) (User, error)
}

// Service holds local account rules.
type Service struct {
	storage Storage
}

// New returns a [Service] that reads accounts through storage.
func New(storage Storage) *Service {
	return &Service{storage: storage}
}

// UserByID returns the account's current identity and assigned role.
// A missing account returns [ErrUserNotFound].
func (s *Service) UserByID(ctx context.Context, id memberid.ID) (User, error) {
	return s.storage.ReadUser(ctx, id)
}
