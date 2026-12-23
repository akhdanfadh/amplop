// Package account owns local users and their credentials.
package account

import (
	"amplop/internal/identity/util/passwordhash"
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

// Service holds local account rules.
type Service struct {
	storage Storage
	budget  *passwordhash.Budget
	// unknownHash is what an unknown email's password is checked against.
	unknownHash passwordhash.Hash
}

// New returns a [Service] that reads accounts through storage and takes the
// memory to check a password from budget.
func New(storage Storage, budget *passwordhash.Budget) *Service {
	return &Service{storage: storage, budget: budget, unknownHash: passwordhash.From(dummyPasswordHash)}
}
