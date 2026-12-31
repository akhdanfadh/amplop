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

// ErrCurrentPassword means the new password is the one the account has, which
// a recovery that removes the system email settings does not take.
var ErrCurrentPassword = errors.New("this is the account's current password; choose another, nothing changed")

// Options says what a recovery does beyond the account.
type Options struct {
	// RemoveSystemEmail also removes the system email settings, the counted
	// test messages, and every account's password reset links, for settings
	// someone else saved from the account.
	RemoveSystemEmail bool
}

// RemovedSystemEmail is the system email settings a recovery removed, without
// their password.
type RemovedSystemEmail struct {
	systememail.Server
	FromAddress string
	FromName    string
}

// Command restores password access for a host operator, without encryption keys.
type Command struct {
	storage Storage
	budget  *passwordhash.Budget
	now     func() time.Time
}

// NewCommand returns a [Command] that reads and changes accounts through
// storage, takes the memory to hash a password from budget, and dates
// recoveries by now.
func NewCommand(storage Storage, budget *passwordhash.Budget, now func() time.Time) *Command {
	return &Command{storage: storage, budget: budget, now: now}
}

// Recover replaces an administrator's password and removes old authentication
// data. It also does what options asks, and returns the system email settings
// it removed, nil when it removed none. It returns [ErrCurrentPassword] when
// options asks to remove them and password is the account's current one.
func (c *Command) Recover(ctx context.Context, email string, password sensitive.Text, options Options) (*RemovedSystemEmail, error) {
	// 1. Refuse a target that is not an administrator.
	credentials, err := c.administrator(ctx, email)
	if err != nil {
		return nil, err
	}

	// 2. Refuse a password that breaks the rule.
	if err := account.ValidatePassword(password); err != nil {
		return nil, err
	}

	// 3. Refuse the current password when someone else may have been in the
	// account: it may be one they know, and it alone will open the account. An
	// older one is not checked.
	if options.RemoveSystemEmail {
		current, err := credentials.PasswordHash.Verify(ctx, c.budget, password)
		if err != nil {
			return nil, err
		}
		if current {
			return nil, ErrCurrentPassword
		}
	}

	// 4. Finish Argon2id before acquiring the user lock.
	hash, err := passwordhash.New(ctx, c.budget, password)
	if err != nil {
		return nil, err
	}

	// 5. Under the user's lock, check the role again and replace the
	// password.
	return c.storage.UpdateRecovery(ctx, credentials.User.ID, options, func(user account.User) (Change, error) {
		if user.Role != account.RoleAdmin {
			return Change{}, ErrForbidden
		}
		return Change{PasswordHash: hash, At: c.now()}, nil
	})
}

// Administrator checks the recovery target before the command reads a password.
// [Command.Recover] repeats the lookup and checks the role again under the
// storage lock. It returns [emailaddress.ErrInvalid] for an invalid email.
func (c *Command) Administrator(ctx context.Context, email string) (account.User, error) {
	credentials, err := c.administrator(ctx, email)
	return credentials.User, err
}

// administrator is [Command.Administrator] with the account's password hash.
func (c *Command) administrator(ctx context.Context, email string) (account.Credentials, error) {
	email, err := emailaddress.Parse(email)
	if err != nil {
		return account.Credentials{}, err
	}
	credentials, err := c.storage.ReadCredentials(ctx, email)
	if err != nil {
		return account.Credentials{}, err
	}
	if credentials.User.Role != account.RoleAdmin {
		return account.Credentials{}, ErrForbidden
	}
	return credentials, nil
}

// MailServer returns the mail server amplop sends its emails through, nil when
// no settings are saved, so the command can name it. It returns storage's
// error.
func (c *Command) MailServer(ctx context.Context) (*systememail.Server, error) {
	saved, err := c.storage.ReadSystemEmail(ctx)
	if err != nil || saved == nil {
		return nil, err
	}
	return &saved.Server, nil
}

// NoticeBlocker returns why system email cannot send the recovery notice
// now, [NoticeNotConfigured] or [NoticeNotTested], or "" when it can. It
// reads no keys, so the command can tell the operator before the worker
// tries. It returns storage's error.
func (c *Command) NoticeBlocker(ctx context.Context) (NoticeOutcome, error) {
	// System email owns the rule. The command reads the row itself because
	// it has no keys and no mail server to build system email's service with.
	saved, err := c.storage.ReadSystemEmail(ctx)
	if err != nil {
		return "", err
	}
	if _, err := systememail.CheckSettings(saved, noticeRequiresTested); err != nil {
		outcome, err := systememail.SendOutcome(err, errNoticeNotSent)
		return NoticeOutcome(outcome), err
	}
	return "", nil
}
