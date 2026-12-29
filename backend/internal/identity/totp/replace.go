package totp

import (
	"context"
	"errors"
	"time"

	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// ErrNotOn means a confirmed authenticator is required for this operation.
var ErrNotOn = errors.New("TOTP is not on")

// ReplaceBackupCodes requires a checked member's ID and a fresh TOTP code,
// not a backup code. It makes a new set that waits, replacing any earlier
// waiting set; the active codes keep working until
// [Service.FinishReplacement]. It returns [ErrNotOn], [ErrInvalidCode], or
// the attempt limit's error.
//
// DESIGN: replacing takes two steps: a fresh authenticator code makes a new
// set that waits while the old one still works, and its one-time token swaps
// them. The new codes appear only in the first step's answer.
func (s *Service) ReplaceBackupCodes(ctx context.Context, userID memberid.ID, code sensitive.Text) (Codes, error) {
	var set waitingSet
	var expiresAt time.Time
	// 1. Reserve an attempt before any code is verified.
	err := s.verifier.Reserve(ctx, userID, func(attempt *Attempt) error {
		// 2. Make the codes before taking the member's write lock: salted
		// hashes are slow. They keep no display copy, so nothing can show
		// them again.
		var err error
		if set, err = newWaitingSet(ctx, s.budget); err != nil {
			return err
		}
		return s.storage.UpdateTOTP(ctx, userID, func(current Record) (Change, error) {
			// 3. Under the member's lock, refuse when two-factor is off.
			if current.Factor == nil || current.Factor.ConfirmedAt == nil {
				return Change{}, ErrNotOn
			}

			// 4. Verify the code, and save its step with the waiting set.
			next, err := attempt.Verify(*current.Factor, code)
			if err != nil {
				return Change{}, err
			}
			expiresAt = s.now().Add(EnrollmentLifetime)
			return Change{
				Factor: &next, Waiting: set.waiting(expiresAt),
				AttemptID: attempt.ID(),
			}, nil
		})
	})
	if err != nil {
		return Codes{}, err
	}

	// 5. Return the codes and token only after they are saved. A lost answer
	// loses them; a fresh code makes another set.
	return set.codes(expiresAt), nil
}

// FinishReplacement activates the waiting set token belongs to, replacing
// every active code, and returns how many codes are now active. It returns
// [ErrNotOn] when TOTP is off, and [ErrNotWaiting] when no live set waits
// for token.
func (s *Service) FinishReplacement(ctx context.Context, userID memberid.ID, token sensitive.Text) (int, error) {
	var active int
	err := s.storage.UpdateTOTP(ctx, userID, func(current Record) (Change, error) {
		if current.Factor == nil || current.Factor.ConfirmedAt == nil {
			return Change{}, ErrNotOn
		}
		if err := VerifyWaiting(current.Waiting, token, s.now()); err != nil {
			return Change{}, err
		}
		active = len(current.Waiting.Hashes)
		return Change{DeleteWaiting: true, BackupHashes: current.Waiting.Hashes}, nil
	})
	if err != nil {
		return 0, err
	}
	return active, nil
}
