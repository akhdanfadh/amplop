// Package registration lets visitors create member accounts while an
// administrator keeps registration open.
package registration

import (
	"log/slog"
	"net/url"
	"time"

	"amplop/internal/identity/maintenance"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/util/passwordhash"
)

// Status is whether visitors can register now.
type Status string

// The statuses registration can have.
const (
	StatusClosed Status = "closed"
	StatusOpen   Status = "open"
	// StatusPaused is open, but the current system email settings have not
	// passed a test, so registration links cannot be trusted to arrive.
	StatusPaused Status = "paused"
)

// Action is a change an administrator can ask of registration, and the one
// [Storage.UpdateRegistration] saves.
type Action string

// The actions, each with what it saves; [Actions] lists all but
// [ActionKeep].
const (
	ActionKeep  Action = ""      // nothing is saved
	ActionOpen  Action = "open"  // registration is open
	ActionClose Action = "close" // registration is closed, its attempts and links deleted
)

// Actions returns a new slice of the actions an administrator can ask of
// registration, in the order the API lists them; [ActionKeep] is none.
func Actions() []Action {
	return []Action{ActionOpen, ActionClose}
}

// LinkLifetime is how long a registration link works.
const LinkLifetime = 24 * time.Hour

// Record is the saved state and the system email settings it is judged
// with.
type Record struct {
	Open        bool
	SystemEmail *systememail.Record // nil: no settings are saved
}

// Service opens and closes registration, answers visitors' requests by
// email, creates members from the emailed links, and deletes expired links.
type Service struct {
	storage     Storage
	mail        *systememail.Service
	maintenance *maintenance.Service
	budget      *passwordhash.Budget
	publicURL   *url.URL
	now         func() time.Time
	logger      *slog.Logger
}

// New returns a [Service] that keeps its state in storage, emails through
// mail, refuses visitors while maintenanceService says amplop is under
// maintenance, takes the memory to hash a password from budget, starts each
// link with publicURL, dates changes and counts limits by now, and logs
// through logger what each accepted request sent.
func New(storage Storage, mail *systememail.Service, maintenanceService *maintenance.Service, budget *passwordhash.Budget, publicURL *url.URL, now func() time.Time, logger *slog.Logger) *Service {
	return &Service{storage: storage, mail: mail, maintenance: maintenanceService, budget: budget, publicURL: publicURL, now: now, logger: logger}
}
