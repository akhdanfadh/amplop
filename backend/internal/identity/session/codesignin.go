package session

import (
	"context"
	"errors"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// BackupCode is an owned row that must be consumed with session creation.
type BackupCode struct {
	ID   int64
	Hash passwordhash.Hash
}

// CodeSignInState is what the code step reads while the member is locked.
type CodeSignInState struct {
	Challenge   Challenge
	Factor      *totp.Factor
	BackupCodes []BackupCode
	Deactivated bool
}

// CodeAction is what a sign-in code check commits.
type CodeAction int

// The code actions: count a failed attempt, delete the challenge, or
// issue the session.
const (
	CodeActionFail CodeAction = iota
	CodeActionDelete
	CodeActionComplete
)

// CodeSignInChange commits failed-code counts as well as successful sign-ins.
type CodeSignInChange struct {
	Action       CodeAction
	Failures     int
	Factor       *totp.Factor
	Session      State
	Expiry       Expiry
	BackupCodeID int64
	AttemptID    int64
}

// CompleteSignIn returns a session secret only after consuming both proofs commits.
// The new session keeps the device details of this code request.
// It deletes a deactivated account's challenge that is still in time and
// returns [account.ErrDeactivated].
func (s *Service) CompleteSignIn(ctx context.Context, challenge, code sensitive.Text, device Device) (SignedIn, error) {
	// 1. Refuse a malformed secret before any storage.
	hash, err := randomsecret.Hash(challenge)
	if err != nil {
		return SignedIn{}, ErrInvalidChallenge
	}

	// 2. Find the challenge's user. This lookup only locates the limiter's
	// owner; storage reads the challenge again under the owner's lock.
	userID, err := s.storage.ChallengeUser(ctx, hash)
	if errors.Is(err, ErrNotFound) {
		return SignedIn{}, ErrInvalidChallenge
	}
	if err != nil {
		return SignedIn{}, err
	}

	// 3. Reserve a code attempt before any code is verified. The verifier
	// gives it back unless a code was found wrong, e.g. with an expired
	// challenge or a save that failed: it made no guess.
	var fresh issued
	err = s.verifier.Reserve(ctx, userID, func(attempt *totp.Attempt) error {
		outcome := ErrInvalidChallenge
		err := s.storage.CompleteSignIn(ctx, userID, hash, func(state CodeSignInState) (CodeSignInChange, error) {
			// 4. Under the member's lock, refuse a challenge that cannot complete
			// before verifying anything. An expired one is refused before anything
			// else is told, and its row stays: its member's next password step or
			// the cleanup deletes it.
			if err := checkChallenge(state.Challenge, s.now); err != nil {
				return CodeSignInChange{}, err
			}
			// The challenge is in time, so the password step's proof still stands
			// and the account's status may be told; the challenge can never
			// complete, so it goes.
			if state.Deactivated {
				outcome = account.ErrDeactivated
				return CodeSignInChange{Action: CodeActionDelete}, nil
			}
			// The factor was turned off since the password step: this challenge can
			// never complete, so it goes.
			if !factorConfirmed(state.Factor) {
				return CodeSignInChange{Action: CodeActionDelete}, nil
			}

			// 5. Verify the code. A wrong code counts against the challenge, and
			// the last allowed failure deletes it.
			factor, backupID, err := verifyCode(ctx, attempt, state, code)
			if errors.Is(err, totp.ErrInvalidCode) {
				failures := state.Challenge.Failures + 1
				if failures >= challengeFailureLimit {
					return CodeSignInChange{Action: CodeActionDelete}, nil
				}
				// Return the code error after commit so this count is not rolled back.
				outcome = totp.ErrInvalidCode
				return CodeSignInChange{Action: CodeActionFail, Failures: failures}, nil
			}
			if err != nil {
				return CodeSignInChange{}, err
			}

			// 6. Issue the session.
			fresh = newSession(device, maxLifetime, s.now)
			outcome = nil
			return CodeSignInChange{
				Action: CodeActionComplete, Factor: factor, Session: fresh.state, Expiry: expiryAt(s.now()),
				BackupCodeID: backupID, AttemptID: attempt.ID(),
			}, nil
		})
		if errors.Is(err, ErrNotFound) {
			return ErrInvalidChallenge
		}
		if err != nil {
			return err
		}
		return outcome
	})
	if err != nil {
		return SignedIn{}, err
	}
	return SignedIn{Step: SignInStepComplete, Secret: fresh.secret, ExpiresAt: fresh.state.ExpiresAt}, nil
}

// verifyCode verifies code through attempt: against the factor's
// authenticator when it has an authenticator code's form, or else against
// the unused backup codes. It returns the factor with the accepted step, or
// the matched backup code's ID.
func verifyCode(ctx context.Context, attempt *totp.Attempt, state CodeSignInState, code sensitive.Text) (*totp.Factor, int64, error) {
	if totp.IsAuthenticatorCode(code) {
		factor, err := attempt.Verify(*state.Factor, code)
		if err != nil {
			return nil, 0, err
		}
		return &factor, 0, nil
	}

	hashes := make([]passwordhash.Hash, len(state.BackupCodes))
	for i, backup := range state.BackupCodes {
		hashes[i] = backup.Hash
	}
	i, err := attempt.MatchBackupCode(ctx, code, hashes)
	if err != nil {
		return nil, 0, err
	}
	return nil, state.BackupCodes[i].ID, nil
}
