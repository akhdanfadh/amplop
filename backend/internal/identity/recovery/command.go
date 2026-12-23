package recovery

import (
	"context"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/sensitive"
)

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

// Recover replaces an administrator's password and removes old authentication data.
// Administrator access requires fresh TOTP enrollment through the web app.
func (c *Command) Recover(ctx context.Context, email string, password sensitive.Text) error {
	// 1. Refuse a target that is not an administrator.
	user, err := c.Administrator(ctx, email)
	if err != nil {
		return err
	}

	// 2. Refuse a password that breaks the rule.
	if err := account.ValidatePassword(password); err != nil {
		return err
	}

	// 3. Finish Argon2id before acquiring the user lock.
	hash, err := passwordhash.New(ctx, c.budget, password)
	if err != nil {
		return err
	}

	// 4. Under the user's lock, check the role again and replace the
	// password.
	return c.storage.UpdateRecovery(ctx, user.ID, func(user account.User) (Change, error) {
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
	email, err := emailaddress.Parse(email)
	if err != nil {
		return account.User{}, err
	}
	credentials, err := c.storage.ReadCredentials(ctx, email)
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
