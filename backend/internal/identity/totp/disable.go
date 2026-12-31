package totp

import (
	"context"
	"uuid"

	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// Disable turns two-factor authentication off for the member with userID,
// offers it anew if they had stopped the offer, and returns the status that
// leaves. It returns [ErrNotOn], [ErrInvalidCode], or the attempt limit's
// error.
func (s *Service) Disable(ctx context.Context, userID memberid.ID, code sensitive.Text) (Status, error) {
	var record StatusRecord
	// 1. Reserve an attempt before any code is verified.
	err := s.verifier.Reserve(ctx, userID, func(attempt *Attempt) error {
		var err error
		record, err = s.storage.DisableTOTP(ctx, userID, attempt.ID(), func(state DisableState) error {
			// 2. Under the member's lock, refuse a factor that is not on before
			// verifying anything.
			if state.Factor == nil || state.Factor.ConfirmedAt == nil {
				return ErrNotOn
			}

			// 3. Verify the code: an authenticator's, or else a backup code,
			// which needs no encryption key. Deleting the factor uses up the
			// accepted step and every backup code, so neither result is saved.
			if IsAuthenticatorCode(code) {
				_, err := attempt.Verify(*state.Factor, code)
				return err
			}
			_, err := attempt.MatchBackupCode(ctx, code, state.BackupHashes)
			return err
		})
		return err
	})
	if err != nil {
		return Status{}, err
	}
	// No factor is left, so the status is the same for every session.
	return statusOf(record, uuid.Nil(), s.now()), nil
}
