// Package recovery is host recovery of an administrator account: [Service]
// replaces its password and removes its old authentication data, for the
// recover-admin command, and [Notices] tells every administrator that it
// happened, from the worker.
package recovery

import (
	"context"
	"errors"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/sensitive"
)

// ErrForbidden means the account to recover is not an administrator.
var ErrForbidden = errors.New("recovery requires an administrator")

// Result contains only counts of removed authentication data.
type Result struct {
	Factors        int64
	BackupCodes    int64
	Sessions       int64
	Challenges     int64
	TOTPAttempts   int64
	SignInAttempts int64
	ResetLinks     int64 // password reset links, deleted so none can undo the recovery
}

// Change is what [Service.Recover] saves: the new password's hash and
// when the recovery happens, which its audit event records and its notice
// reports.
type Change struct {
	PasswordHash string
	At           time.Time
}

type recoveryStore interface {
	ReadCredentials(ctx context.Context, email string) (account.Credentials, error)

	// UpdateRecovery locks the user before calling update. It saves the
	// returned hash, clears authentication data, records an audit event at
	// the returned time, and saves the recovery notice for the worker,
	// atomically.
	UpdateRecovery(ctx context.Context, userID int64, update func(account.User) (Change, error)) (Result, error)

	// ReadSystemEmail returns the saved system email settings, nil when
	// none are saved.
	ReadSystemEmail(ctx context.Context) (*systememail.Record, error)
}

// Service restores password access for a host operator, without encryption keys.
type Service struct {
	storage recoveryStore
	now     func() time.Time
}

// NewService returns a Service that reads and changes accounts through
// storage and dates recoveries by now.
func NewService(storage recoveryStore, now func() time.Time) *Service {
	return &Service{storage: storage, now: now}
}

// Recover replaces an administrator's password and removes old authentication data.
// Administrator access requires fresh TOTP enrollment through the web app.
func (s *Service) Recover(ctx context.Context, email, password string) (Result, error) {
	// 1. Refuse a target that is not an administrator.
	user, err := s.Administrator(ctx, email)
	if err != nil {
		return Result{}, err
	}

	// 2. Refuse a password that breaks the rule.
	if err := account.ValidatePassword(sensitive.NewText(password)); err != nil {
		return Result{}, err
	}

	// 3. Finish Argon2id before acquiring the user lock.
	hash, err := passwordhash.New(ctx, sensitive.NewText(password))
	if err != nil {
		return Result{}, err
	}

	// 4. Under the user's lock, check the role again and replace the
	// password.
	return s.storage.UpdateRecovery(ctx, user.ID.Int64(), func(user account.User) (Change, error) {
		if user.Role != account.RoleAdmin {
			return Change{}, ErrForbidden
		}
		return Change{PasswordHash: hash.Reveal(), At: s.now().UTC()}, nil
	})
}

// Administrator checks the recovery target before the command reads a password.
// [Service.Recover] repeats the lookup and checks the role again under the
// storage lock. It returns [emailaddress.ErrInvalid] for an invalid email.
func (s *Service) Administrator(ctx context.Context, email string) (account.User, error) {
	email, err := emailaddress.Parse(email)
	if err != nil {
		return account.User{}, err
	}
	credentials, err := s.storage.ReadCredentials(ctx, email)
	if err != nil {
		return account.User{}, err
	}
	if credentials.User.Role != account.RoleAdmin {
		return account.User{}, ErrForbidden
	}
	return credentials.User, nil
}

// NoticeBlocker returns why system email cannot send the recovery notice
// now, [NoticeNotConfigured] or [NoticeNotTested], or "" when it can. It
// reads no keys, so the command can tell the operator before the worker
// tries. It returns storage's error.
func (s *Service) NoticeBlocker(ctx context.Context) (NoticeOutcome, error) {
	settings, err := s.storage.ReadSystemEmail(ctx)
	switch {
	case err != nil:
		return "", err
	case settings == nil:
		return NoticeNotConfigured, nil
	case settings.TestedAt == nil:
		return NoticeNotTested, nil
	}
	return "", nil
}
