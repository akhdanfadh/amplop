package session

import (
	"context"
	"errors"
	"strconv"

	"amplop/internal/identity/account"
	"amplop/internal/identity/totp"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

const signInCodeDigits = 6 // RFC 4226 minimum; matches the authenticator settings.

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

	// 3. Reserve an attempt before any code is verified.
	attemptID, err := s.codeThrottle.Begin(ctx, userID)
	if err != nil {
		return SignedIn{}, err
	}

	var result SignedIn
	outcome := ErrInvalidChallenge
	verified := false
	err = s.storage.CompleteSignIn(ctx, userID, hash, func(state CodeSignInState) (CodeSignInChange, error) {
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

		// 5. Decrypt the factor's secret, for a TOTP code only.
		var secret sensitive.Text
		if isTOTPCode(code.Reveal()) {
			var err error
			secret, err = s.keys.Open(state.Factor.Secret, "totp:"+strconv.FormatInt(userID.Int64(), 10))
			if err != nil {
				return CodeSignInChange{}, err
			}
		}

		// 6. Verify the code. A wrong code counts against the challenge, and
		// the last allowed failure deletes it.
		factor, backupID, err := s.verifyCode(ctx, state, secret, code)
		verified = guessed(err)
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

		// 7. Issue the session.
		issued := newSession(device, maxLifetime, s.now)
		result = SignedIn{Step: SignInStepComplete, Secret: issued.secret, ExpiresAt: issued.state.ExpiresAt}
		outcome = nil
		return CodeSignInChange{
			Action: CodeActionComplete, Factor: factor, Session: issued.state, Expiry: expiryAt(s.now()),
			BackupCodeID: backupID, AttemptID: attemptID,
		}, nil
	})

	// 8. Release the attempt when no code was verified. A request refused
	// before that, e.g. with an expired challenge, made no guess.
	if (err != nil || outcome != nil) && !verified {
		s.codeThrottle.Release(ctx, attemptID)
	}
	if errors.Is(err, ErrNotFound) {
		return SignedIn{}, ErrInvalidChallenge
	}
	if err != nil {
		return SignedIn{}, err
	}
	if outcome != nil {
		return SignedIn{}, outcome
	}
	return result, nil
}

// guessed reports whether a code check that ended with err compared the
// code with anything. A request that ended while it waited to compare,
// which [totp.MatchBackupCode] marks with [totp.ErrNotVerified], made no
// guess, so its attempt is given back.
func guessed(err error) bool {
	return !errors.Is(err, totp.ErrNotVerified)
}

// verifyCode verifies code against the factor's decrypted secret when it is six
// digits, or else against the unused backup codes. It returns the factor with
// the accepted step, or the matched backup code's ID.
func (s *Service) verifyCode(ctx context.Context, state CodeSignInState, secret, code sensitive.Text) (*totp.Factor, int64, error) {
	if isTOTPCode(code.Reveal()) {
		step, err := s.verifier.Verify(secret.Reveal(), code.Reveal(), state.Factor.LastStep)
		if err != nil {
			return nil, 0, err
		}
		factor := *state.Factor
		factor.LastStep = step
		return &factor, 0, nil
	}

	hashes := make([]passwordhash.Hash, len(state.BackupCodes))
	for i, backup := range state.BackupCodes {
		hashes[i] = backup.Hash
	}
	i, err := totp.MatchBackupCode(ctx, code.Reveal(), hashes)
	if err != nil {
		return nil, 0, err
	}
	return nil, state.BackupCodes[i].ID, nil
}

func isTOTPCode(code string) bool {
	if len(code) != signInCodeDigits {
		return false
	}
	for _, digit := range []byte(code) {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}
