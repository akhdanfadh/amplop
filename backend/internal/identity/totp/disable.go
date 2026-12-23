package totp

import (
	"context"
	"errors"

	"amplop/internal/identity/account"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// ErrDisableForbidden keeps TOTP mandatory for administrators and unknown roles.
var ErrDisableForbidden = errors.New("TOTP cannot be disabled for this role")

// Disable requires a checked member's ID; their role is rechecked inside
// storage. It returns [ErrDisableForbidden], [ErrNotOn], [ErrInvalidCode],
// or the attempt limit's error.
func (s *Service) Disable(ctx context.Context, userID memberid.ID, code sensitive.Text) error {
	// 1. Reserve an attempt before any code is verified.
	return s.verifier.Reserve(ctx, userID, func(attempt *Attempt) error {
		return s.storage.DisableTOTP(ctx, userID, attempt.ID(), func(state DisableState) error {
			// 2. Under the member's lock, refuse before verifying anything. A
			// stale role from HTTP must not race a promotion into turning
			// off an administrator's two-factor.
			if state.Role != account.RoleMember {
				return ErrDisableForbidden
			}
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
