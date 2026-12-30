package totp

import (
	"context"

	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// Disable turns two-factor authentication off for the member with userID. It
// returns [ErrNotOn], [ErrInvalidCode], or the attempt limit's error.
func (s *Service) Disable(ctx context.Context, userID memberid.ID, code sensitive.Text) error {
	// 1. Reserve an attempt before any code is verified.
	return s.verifier.Reserve(ctx, userID, func(attempt *Attempt) error {
		return s.storage.DisableTOTP(ctx, userID, attempt.ID(), func(state DisableState) error {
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
	})
}
