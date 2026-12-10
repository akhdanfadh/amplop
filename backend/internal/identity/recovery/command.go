package recovery

import (
	"context"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/sensitive"
)

// Command restores password access for a host operator, without encryption keys.
type Command struct {
	storage recoveryStore
	now     func() time.Time
}

// NewCommand returns a Command that reads and changes accounts through
// storage and dates recoveries by now.
func NewCommand(storage recoveryStore, now func() time.Time) *Command {
	return &Command{storage: storage, now: now}
}

// Recover replaces an administrator's password and removes old authentication data.
// Administrator access requires fresh TOTP enrollment through the web app.
func (s *Command) Recover(ctx context.Context, email, password string) error {
	// 1. Refuse a target that is not an administrator.
	user, err := s.Administrator(ctx, email)
	if err != nil {
		return err
	}

	// 2. Refuse a password that breaks the rule.
	if err := account.ValidatePassword(sensitive.NewText(password)); err != nil {
		return err
	}

	// 3. Finish Argon2id before acquiring the user lock.
	hash, err := passwordhash.New(ctx, sensitive.NewText(password))
	if err != nil {
		return err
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
// [Command.Recover] repeats the lookup and checks the role again under the
// storage lock. It returns [emailaddress.ErrInvalid] for an invalid email.
func (s *Command) Administrator(ctx context.Context, email string) (account.User, error) {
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
func (s *Command) NoticeBlocker(ctx context.Context) (NoticeOutcome, error) {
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
