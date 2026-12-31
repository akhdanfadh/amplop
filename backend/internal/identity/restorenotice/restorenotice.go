// Package restorenotice tells each member that amplop's database was restored
// from a backup, by a notice in the app.
package restorenotice

import (
	"context"
	"time"

	"amplop/internal/util/memberid"
)

// Notice is the restore a member is told of in the app.
type Notice struct {
	RestoredAt time.Time  // when the restore was recorded
	DataAsOf   *time.Time // the time the data is from; nil when not known
	// When the member dismissed the banner; nil when they have not.
	DismissedAt *time.Time
}

// Service shows and dismisses the notice in the app.
type Service struct {
	storage Storage
	now     func() time.Time
}

// New returns a [Service] on storage that takes the time from now.
func New(storage Storage, now func() time.Time) *Service {
	return &Service{storage: storage, now: now}
}

// Current returns the notice of the user with userID, dismissed or not, nil
// for none, or storage's error.
func (s *Service) Current(ctx context.Context, userID memberid.ID) (*Notice, error) {
	return s.storage.ReadRestoreNotice(ctx, userID)
}

// Dismiss ends the banner of the user with userID, in every browser. It
// returns storage's error.
func (s *Service) Dismiss(ctx context.Context, userID memberid.ID) error {
	return s.storage.DismissRestoreNotice(ctx, userID, s.now())
}
