package totp

import (
	"context"
	"errors"
	"net/netip"
	"strconv"
	"strings"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/util/memberid"
	"amplop/internal/util/randomsecret"
	"amplop/internal/util/sensitive"
)

// State identifies whether a factor is absent, being set up, past its enrollment
// time, or confirmed.
type State string

// The factor states; expired is a pending one past its enrollment time.
const (
	StateOff     State = "off"
	StatePending State = "pending"
	StateExpired State = "expired"
	StateOn      State = "on"
)

// EnrollmentLifetime bounds an unfinished enrollment from its start, and a waiting
// replacement set from the code check that made it. An enrollment has one
// clock: continuing it or checking its code does not restart it. Product
// policy: long enough to scan a code and save the backup codes, short enough
// that a forgotten enrollment does not stay open.
const EnrollmentLifetime = 15 * time.Minute

var (
	// ErrAlreadyOn prevents replacing a confirmed authenticator through enrollment.
	ErrAlreadyOn = errors.New("TOTP is already on")

	// ErrNotPending means no unfinished enrollment exists.
	ErrNotPending = errors.New("TOTP enrollment is not pending")

	// ErrEnrollmentExpired means the unfinished enrollment started [EnrollmentLifetime] or
	// more ago and can no longer be finished.
	ErrEnrollmentExpired = errors.New("TOTP enrollment expired")

	// ErrCodeChecked means the enrollment's code was already checked, so its
	// backup codes wait to be saved.
	ErrCodeChecked = errors.New("TOTP enrollment code already checked")

	// ErrNotWaiting means no live backup-code set waits for this token.
	ErrNotWaiting = errors.New("no backup codes waiting")
)

// CheckEnrollment returns [ErrEnrollmentExpired] for an unconfirmed factor whose enrollment
// started [EnrollmentLifetime] or more before now, and nil otherwise. An
// expired enrollment stays saved, so the status can say it expired.
func CheckEnrollment(factor Factor, now time.Time) error {
	if factor.ConfirmedAt == nil && !now.Before(factor.StartedAt.Add(EnrollmentLifetime)) {
		return ErrEnrollmentExpired
	}
	return nil
}

// checkWaiting returns [ErrNotWaiting] unless waiting is present and not
// expired at now: an expired set may still be saved, so every reader refuses
// it.
func checkWaiting(waiting *Waiting, now time.Time) error {
	if waiting == nil || !now.Before(waiting.ExpiresAt) {
		return ErrNotWaiting
	}
	return nil
}

// VerifyWaiting returns [ErrNotWaiting] unless waiting is present, not
// expired at now, and token is its one-time token.
func VerifyWaiting(waiting *Waiting, token sensitive.Text, now time.Time) error {
	if err := checkWaiting(waiting, now); err != nil {
		return err
	}
	hash, err := randomsecret.Hash(token)
	if err != nil || hash != waiting.TokenHash {
		return ErrNotWaiting
	}
	return nil
}

// Started is the enrollment data shown to the member after storage commits.
type Started struct {
	Secret sensitive.Text
	URI    sensitive.Text
}

// Status contains only display data, never the stored secret.
type Status struct {
	State              State
	BackupCodesLeft    int
	BackupCodesWaiting bool
}

// StartEnrollment checks user's password, then starts an enrollment, or
// continues an unfinished one by returning its secret again. An expired
// enrollment is replaced. It returns [ErrCodeChecked] once the enrollment's
// code was checked, [ErrAlreadyOn] for a confirmed factor, and the password
// check's errors. Starting again leaves the member's code attempts counted.
func (s *Service) StartEnrollment(ctx context.Context, user account.User, password sensitive.Text, addr netip.Addr) (Started, error) {
	// 1. Check the password before any secret is made or shown: a session
	// cookie alone must not reveal or add an authenticator.
	if err := s.passwords.VerifyPassword(ctx, user, password, addr); err != nil {
		return Started{}, err
	}

	// 2. Create and seal a secret before storage takes its lock, in case
	// there is no enrollment to continue.
	fresh, err := newEnrollment(user.Email)
	if err != nil {
		return Started{}, err
	}
	owner := secretOwner(user.ID)
	sealed := s.keys.Seal(fresh.secret, owner)

	// 3. Under the member's lock, continue a live enrollment or save the new one.
	var started Started
	err = s.storage.UpdateTOTP(ctx, user.ID, func(current Record) (Change, error) {
		now := s.now().UTC()
		if factor := current.Factor; factor != nil {
			if factor.ConfirmedAt != nil {
				return Change{}, ErrAlreadyOn
			}
			if CheckEnrollment(*factor, now) == nil {
				if current.Waiting != nil {
					return Change{}, ErrCodeChecked
				}
				secret, err := s.keys.Open(factor.Secret, owner)
				if err != nil {
					return Change{}, err
				}
				existing, err := existingEnrollment(user.Email, secret)
				if err != nil {
					return Change{}, err
				}
				started = Started{Secret: existing.secret, URI: existing.uri}
				return Change{}, nil
			}
		}

		started = Started{Secret: fresh.secret, URI: fresh.uri}
		factor := Factor{Secret: sealed, LastStep: -1, StartedAt: now}
		return Change{Factor: &factor, DeleteWaiting: true}, nil
	})
	if err != nil {
		return Started{}, err
	}
	return started, nil
}

// Codes is a waiting backup-code set to show, and the one-time token that
// activates it.
type Codes struct {
	Codes []sensitive.Text
	Token sensitive.Text
}

// VerifyEnrollmentCode verifies a code from the unfinished enrollment's
// authenticator, then makes the backup codes that wait for the member to
// save them. Two-factor stays off. It returns [ErrNotPending],
// [ErrAlreadyOn], [ErrEnrollmentExpired], [ErrCodeChecked],
// [ErrInvalidCode], or the attempt limit's error.
func (s *Service) VerifyEnrollmentCode(ctx context.Context, userID memberid.ID, code sensitive.Text) (Codes, error) {
	var set waitingSet
	// 1. Reserve an attempt before any code is verified.
	err := s.verifier.Reserve(ctx, userID, func(attempt *Attempt) error {
		// 2. Make the codes and seal their display copy before taking the
		// member's write lock: salted hashes are slow.
		var err error
		if set, err = newWaitingSet(ctx); err != nil {
			return err
		}
		set.sealCopy(s.keys, userID)
		return s.storage.UpdateTOTP(ctx, userID, func(current Record) (Change, error) {
			// 3. Under the member's lock, refuse anything but a live
			// enrollment whose code is unchecked.
			factor := current.Factor
			if factor == nil {
				return Change{}, ErrNotPending
			}
			if factor.ConfirmedAt != nil {
				return Change{}, ErrAlreadyOn
			}
			if err := CheckEnrollment(*factor, s.now()); err != nil {
				return Change{}, err
			}
			if current.Waiting != nil {
				return Change{}, ErrCodeChecked
			}

			// 4. Verify the code, and save its step with the waiting set.
			// The codes wait only as long as the enrollment lives.
			next, err := attempt.Verify(*factor, code)
			if err != nil {
				return Change{}, err
			}
			return Change{
				Factor: &next, Waiting: set.waiting(factor.StartedAt.Add(EnrollmentLifetime)),
				AttemptID: attempt.ID(),
			}, nil
		})
	})
	if err != nil {
		return Codes{}, err
	}

	// 5. Return the codes and token only after they are saved, so a lost
	// response can be shown again.
	return set.codes(), nil
}

// ShowWaitingCodes checks user's password, then returns an unfinished
// enrollment's waiting backup codes again with a fresh one-time token, which
// replaces the earlier one. It returns [ErrAlreadyOn] once two-factor is on,
// [ErrEnrollmentExpired] for an expired enrollment, [ErrNotWaiting] when no
// live set waits, and the password check's errors.
//
// DESIGN: only an enrollment's codes are shown again. While two-factor is
// off the password is the account's only proof, so showing them behind it
// gives no one more than the password already does. Once it is on, new codes
// appear only in the answer to [Service.ReplaceBackupCodes], which proved the
// authenticator: showing them behind the password alone would let someone
// with a stolen session cookie and password take over the backup codes.
func (s *Service) ShowWaitingCodes(ctx context.Context, user account.User, password sensitive.Text, addr netip.Addr) (Codes, error) {
	// 1. Check the password before showing codes, as for the enrollment secret.
	if err := s.passwords.VerifyPassword(ctx, user, password, addr); err != nil {
		return Codes{}, err
	}

	token, tokenHash := randomsecret.New()
	var codes []sensitive.Text
	err := s.storage.UpdateTOTP(ctx, user.ID, func(current Record) (Change, error) {
		// 2. Under the member's lock, refuse a confirmed factor, an expired
		// enrollment, or a set that ended.
		now := s.now()
		if current.Factor == nil {
			return Change{}, ErrNotWaiting
		}
		if current.Factor.ConfirmedAt != nil {
			return Change{}, ErrAlreadyOn
		}
		if err := CheckEnrollment(*current.Factor, now); err != nil {
			return Change{}, err
		}
		waiting := current.Waiting
		if err := checkWaiting(waiting, now); err != nil {
			return Change{}, err
		}

		// 3. Decrypt the display copy and replace the token.
		plaintext, err := s.keys.Open(waiting.Copy, codesOwner(user.ID))
		if err != nil {
			return Change{}, err
		}
		for code := range strings.SplitSeq(plaintext.Reveal(), displayCopySeparator) {
			codes = append(codes, sensitive.NewText(code))
		}
		next := *waiting
		next.TokenHash = tokenHash
		return Change{Waiting: &next}, nil
	})
	if err != nil {
		return Codes{}, err
	}
	return Codes{Codes: codes, Token: token}, nil
}

// CancelEnrollment discards an unfinished enrollment, with any codes
// waiting. Repeating a completed cancellation is safe. It asks for no code and
// needs no encryption key, because it cannot remove a confirmed authenticator:
// that returns [ErrAlreadyOn].
func (s *Service) CancelEnrollment(ctx context.Context, userID memberid.ID) error {
	// Check the factor under the member's lock, so finishing the enrollment
	// cannot race this deletion.
	return s.storage.CancelTOTP(ctx, userID, func(current *Factor) error {
		if current != nil && current.ConfirmedAt != nil {
			return ErrAlreadyOn
		}
		return nil
	})
}

// Status reports off for a missing factor, pending or expired for an
// unfinished enrollment, and on for a confirmed factor, with whether a live
// backup-code set waits to be saved.
func (s *Service) Status(ctx context.Context, userID memberid.ID) (Status, error) {
	record, err := s.storage.ReadTOTPStatus(ctx, userID)
	if err != nil {
		return Status{}, err
	}
	if record == nil {
		return Status{State: StateOff}, nil
	}

	now := s.now()
	waiting := record.WaitingExpiresAt != nil && now.Before(*record.WaitingExpiresAt)
	if record.ConfirmedAt == nil {
		if CheckEnrollment(Factor{StartedAt: record.StartedAt}, now) != nil {
			return Status{State: StateExpired}, nil
		}
		return Status{State: StatePending, BackupCodesWaiting: waiting}, nil
	}
	return Status{State: StateOn, BackupCodesLeft: record.BackupCodesLeft, BackupCodesWaiting: waiting}, nil
}

// secretOwner binds an encrypted authenticator secret to its member.
func secretOwner(userID memberid.ID) string {
	return "totp:" + strconv.FormatInt(userID.Int64(), 10)
}
