package totp

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/pquerna/otp/hotp"

	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/attemptlimit"
	"amplop/internal/util/encryption"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"
)

// ErrInvalidCode covers wrong, malformed, expired, and already accepted codes.
var ErrInvalidCode = errors.New("invalid TOTP code")

var (
	errSecret = errors.New("invalid stored TOTP secret")
	errClock  = errors.New("TOTP clock is before the Unix epoch")
)

// The limits on a member's code attempts. Authenticator, backup and already
// used codes share them, over sign-in, the enrollment's code check, the
// replacement of backup codes and the turn-off. Product policy: OWASP
// recommends strict limits without prescribing values.
// https://cheatsheetseries.owasp.org/cheatsheets/Multifactor_Authentication_Cheat_Sheet.html#one-time-password-otp-handling-and-storage
// https://cheatsheetseries.owasp.org/cheatsheets/Authentication_Cheat_Sheet.html#login-throttling
var (
	shortLimit = attemptlimit.Limit{Window: 15 * time.Minute, Max: 5}
	longLimit  = attemptlimit.Limit{Window: 24 * time.Hour, Max: 20}
)

// ErrThrottled means recent code attempts have exhausted a member's allowance.
var ErrThrottled = errors.New("TOTP code attempts throttled")

// releaseTimeout bounds how long [Verifier.release] may take.
const releaseTimeout = 5 * time.Second

// Verifier compares authenticator and backup codes with what a member has
// saved, under the member's code limit: a code is compared only through
// an [Attempt], which [Verifier.Reserve] makes. The package's README.md says
// why it is a type of its own.
type Verifier struct {
	storage Storage
	keys    *encryption.Keyring
	budget  *passwordhash.Budget
	now     func() time.Time
	logger  *slog.Logger
}

// NewVerifier returns a Verifier that counts attempts in storage, opens a
// factor's secret with keys, takes the memory of each backup code's check
// from budget, reads the code window and the limits' windows from now, and
// logs a refusal and a failed release, neither with a code or a secret, to
// logger.
func NewVerifier(storage Storage, keys *encryption.Keyring, budget *passwordhash.Budget, now func() time.Time, logger *slog.Logger) *Verifier {
	return &Verifier{storage: storage, keys: keys, budget: budget, now: now, logger: logger}
}

// Reserve reserves a code attempt for userID, calls verify with it, and
// returns verify's error. When one more attempt does not fit the member's
// limits it returns an [*attemptlimit.Error] wrapping [ErrThrottled]
// without calling verify. An attempt that found a code wrong stays saved, so
// it counts, also when a check of backup codes broke off after that
// ([Attempt.MatchBackupCode]). One whose code was accepted is deleted by the
// storage transaction that accepts it ([Attempt.ID]), so the delete rolls
// back with it. Any other attempt whose request failed is given back here,
// so only guesses count, but for one whose request ended while the
// reservation was committing.
func (v *Verifier) Reserve(ctx context.Context, userID memberid.ID, verify func(*Attempt) error) error {
	// 1. Reserve the attempt, if the member's earlier ones leave room,
	// before any code is compared: a reserved attempt counts until it is
	// removed, so guesses sent at once cannot pass the limit together. One
	// whose request ends while the reservation commits stays counted:
	// storage then returns no ID to give back (#24 tracks giving it back).
	now := v.now()
	id, err := v.storage.ReserveTOTPAttempt(ctx, userID, now, now.Add(-longLimit.Window), func(earlier []time.Time) error {
		if wait := attemptlimit.Wait(earlier, now, shortLimit, longLimit); wait > 0 {
			return &attemptlimit.Error{Err: ErrThrottled, Wait: wait}
		}
		return nil
	})
	if errors.Is(err, ErrThrottled) {
		// Sign-in is public, so its request's line names no member: this one
		// does.
		v.logger.WarnContext(ctx, "TOTP code attempts throttled", "user_id", userID)
	}
	if err != nil {
		return err
	}

	// 2. Let the caller verify through the attempt.
	attempt := &Attempt{verifier: v, userID: userID, id: id}
	err = verify(attempt)

	// 3. Give the attempt back unless it found a code wrong. A right code
	// whose save failed, and a request refused before any comparison, made no
	// guess.
	if err != nil && !attempt.mismatched {
		v.release(ctx, id)
	}
	return err
}

// Attempt is one reserved code attempt of a member, and the only way to
// compare a code with what is saved for them. Take one only from
// [Verifier.Reserve]: the zero Attempt reserved nothing.
type Attempt struct {
	verifier *Verifier
	userID   memberid.ID
	id       int64
	// mismatched is whether a code was found wrong, so the attempt was a
	// guess. It is only ever set: a later comparison on the same attempt
	// must not make the guess free.
	mismatched bool
}

// ID returns the ID of the attempt's row, for the storage transaction
// that accepts the code to delete.
func (a *Attempt) ID() int64 {
	return a.id
}

// Verify compares code with the authenticator of factor, the member's
// saved factor, and returns factor with the step the code matched. The
// caller saves it in the transaction that read the factor, so no code is
// accepted twice. It returns [ErrInvalidCode] for a wrong, malformed or
// already accepted code.
func (a *Attempt) Verify(factor Factor, code sensitive.Text) (Factor, error) {
	// Open the secret, which is bound to this member.
	secret, err := a.verifier.keys.Open(factor.Secret, secretOwner(a.userID))
	if err != nil {
		return Factor{}, err
	}

	step, err := a.verifier.verify(secret.Reveal(), code.Reveal(), factor.LastStep)
	if errors.Is(err, ErrInvalidCode) {
		a.mismatched = true
	}
	if err != nil {
		return Factor{}, err
	}
	factor.LastStep = step
	return factor, nil
}

// MatchBackupCode returns the index in stored of the hash code matches,
// ignoring case, whitespace and dashes in code. It returns [ErrInvalidCode]
// when code is malformed or matches none, an error for a damaged hash, and
// the context's error when ctx ends while it waits to compare. A match
// does not use the code up: the caller deletes its row in the transaction
// that read the hashes.
func (a *Attempt) MatchBackupCode(ctx context.Context, code sensitive.Text, stored []passwordhash.Hash) (int, error) {
	i, err := matchBackupCode(ctx, a.verifier.budget, code.Reveal(), stored)
	// A check that broke off before the first comparison made no guess.
	// After one, the code has already failed to match a saved code, and a
	// client that leaves while verifying must not get guesses for free.
	if err != nil && !errors.Is(err, errNotCompared) {
		a.mismatched = true
	}
	return i, err
}

// IsAuthenticatorCode reports whether code has the form of an
// authenticator's code, [CodeDigits] ASCII digits. Any other text is taken
// as a backup code where both are accepted.
func IsAuthenticatorCode(code sensitive.Text) bool {
	return hasCodeForm(code.Reveal())
}

// hasCodeForm reports whether code is as many ASCII digits as an
// authenticator's code has.
func hasCodeForm(code string) bool {
	if len(code) != CodeDigits {
		return false
	}
	for _, digit := range []byte(code) {
		if digit < '0' || digit > '9' {
			return false
		}
	}
	return true
}

// verify returns the matched 30-second step, accepting one step of clock skew.
// Pass -1 when no code has been accepted. [Storage] must lock the factor,
// pass its last accepted step, and save the returned step in the same
// transaction.
func (v *Verifier) verify(secret, code string, lastStep int64) (int64, error) {
	if !hasCodeForm(code) {
		return 0, ErrInvalidCode
	}
	if len(secret) != encodedSecretSize {
		return 0, errSecret
	}
	seconds := v.now().Unix()
	if seconds < 0 {
		return 0, errClock
	}
	current := seconds / period

	// Check newest first so a rare code collision consumes the newest match.
	for step := current + 1; step >= current-1 && step >= 0; step-- {
		matched, err := hotp.ValidateCustom(code, uint64(step), secret, hotp.ValidateOpts{
			Digits:    codeDigits,
			Algorithm: algorithm,
		})
		if err != nil {
			return 0, errSecret
		}
		if !matched {
			continue
		}
		if step <= lastStep {
			return 0, ErrInvalidCode
		}
		return step, nil
	}
	return 0, ErrInvalidCode
}

// release removes attempt id when its request failed and it found no code
// wrong. It logs a failure instead of returning it.
//
// DESIGN: the request already failed with its own error, which is the one to
// report. An attempt that cannot be removed counts until it expires, as a
// wrong code would, so the failure costs the member one attempt, not safety.
func (v *Verifier) release(ctx context.Context, id int64) {
	ctx, cancel := releaseContext(ctx)
	defer cancel()
	if err := v.storage.DeleteTOTPAttempt(ctx, id); err != nil {
		v.logger.WarnContext(ctx, "TOTP attempt not released", "attempt_id", id, "err", err)
	}
}

// releaseContext returns a context to remove an attempt with. It keeps the
// values of ctx, a request's, but not its end, so it is open even when the
// client has gone. It ends [releaseTimeout] from now, so a stuck database
// does not hold the request open, or when the function returned with it is
// called.
func releaseContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), releaseTimeout)
}
