package recovery

import (
	"cmp"
	"context"
	"errors"
	"testing"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/identity/systememail"
	"amplop/internal/identity/util/passwordhash"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// recoveryNow is the time the recovery tests' services read.
var recoveryNow = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)

// recoveryClock reads recoveryNow.
func recoveryClock() time.Time { return recoveryNow }

type recoveryStorage struct {
	user        account.User
	email       string
	hash        string
	at          time.Time
	locked      *account.User
	readErr     error
	writeErr    error
	settings    *systememail.Record
	settingsErr error
}

func (f *recoveryStorage) ReadSystemEmail(context.Context) (*systememail.Record, error) {
	return f.settings, f.settingsErr
}

func (f *recoveryStorage) ReadCredentials(_ context.Context, email string) (account.Credentials, error) {
	f.email = email
	return account.Credentials{User: f.user}, f.readErr
}

func (f *recoveryStorage) UpdateRecovery(_ context.Context, _ int64, update func(account.User) (Change, error)) (Result, error) {
	user := f.user
	if f.locked != nil {
		user = *f.locked
	}
	change, err := update(user)
	if err != nil {
		return Result{}, err
	}
	if f.writeErr != nil {
		return Result{}, f.writeErr
	}
	f.hash, f.at = change.PasswordHash, change.At
	return Result{Sessions: 2}, nil
}

func TestRecovery(t *testing.T) {
	storage := &recoveryStorage{user: account.User{ID: memberid.From(1), Email: "admin@example.com", Role: account.RoleAdmin}}
	password := "a new recovery password"

	result, err := NewService(storage, recoveryClock).Recover(t.Context(), " \tADMIN@Example.COM\t", password)

	require.NoError(t, err)
	assert.Equal(t, "admin@example.com", storage.email)
	assert.Equal(t, int64(2), result.Sessions)
	match, err := passwordhash.From(storage.hash).Verify(t.Context(), sensitive.NewText(password))
	require.NoError(t, err)
	assert.True(t, match)
	assert.Equal(t, recoveryNow, storage.at)
}

func TestRecoveryRejected(t *testing.T) {
	lost := errors.New("storage unavailable")
	for _, c := range []struct {
		name, email       string
		password          string
		role              account.Role
		locked            *account.User
		readErr, writeErr error
		want              error
	}{
		{name: "invalid email", email: "admin.example.com", want: emailaddress.ErrInvalid},
		{name: "invalid password", role: account.RoleAdmin, password: "too short", want: account.ErrPasswordInvalid},
		{name: "missing", readErr: account.ErrUserNotFound, want: account.ErrUserNotFound},
		{name: "member", role: account.RoleMember, want: ErrForbidden},
		{name: "unknown role", role: account.Role("future"), want: ErrForbidden},
		{name: "demoted", role: account.RoleAdmin, locked: &account.User{Role: account.RoleMember}, want: ErrForbidden},
		{name: "read failure", readErr: lost, want: lost},
		{name: "write failure", role: account.RoleAdmin, writeErr: lost, want: lost},
	} {
		t.Run(c.name, func(t *testing.T) {
			storage := &recoveryStorage{user: account.User{ID: memberid.From(1), Role: c.role}, locked: c.locked, readErr: c.readErr, writeErr: c.writeErr}
			email := cmp.Or(c.email, "admin@example.com")

			password := cmp.Or(c.password, "a new recovery password")

			result, err := NewService(storage, recoveryClock).Recover(t.Context(), email, password)

			require.ErrorIs(t, err, c.want)
			assert.Zero(t, result)
			assert.Empty(t, storage.hash)
		})
	}
}

func TestRecoveryAdministrator(t *testing.T) {
	storage := &recoveryStorage{user: account.User{ID: memberid.From(1), Email: "admin@example.com", Role: account.RoleAdmin}}
	service := NewService(storage, recoveryClock)

	user, err := service.Administrator(t.Context(), " \tADMIN@Example.COM\t")

	require.NoError(t, err)
	assert.Equal(t, storage.user, user)
	assert.Equal(t, "admin@example.com", storage.email)
	assert.Empty(t, storage.hash)
	storage.user.Role = account.RoleMember
	_, err = service.Administrator(t.Context(), "admin@example.com")
	require.ErrorIs(t, err, ErrForbidden)
	storage.readErr = account.ErrUserNotFound
	_, err = service.Administrator(t.Context(), "admin@example.com")
	require.ErrorIs(t, err, account.ErrUserNotFound)
}

// NoticeBlocker says why system email cannot send the recovery notice, or
// nothing when it can, so the command can tell the operator.
func TestRecoveryNoticeBlocker(t *testing.T) {
	tested := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	cases := map[string]struct {
		settings *systememail.Record
		want     NoticeOutcome
	}{
		"not configured": {want: NoticeNotConfigured},
		"not tested":     {settings: &systememail.Record{}, want: NoticeNotTested},
		"ready":          {settings: &systememail.Record{TestedAt: &tested}},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			blocker, err := NewService(&recoveryStorage{settings: c.settings}, recoveryClock).NoticeBlocker(t.Context())
			require.NoError(t, err)

			assert.Equal(t, c.want, blocker)
		})
	}
}

// A settings read that fails is returned.
func TestRecoveryNoticeBlockerError(t *testing.T) {
	lost := errors.New("connection lost")

	_, err := NewService(&recoveryStorage{settingsErr: lost}, recoveryClock).NoticeBlocker(t.Context())

	require.ErrorIs(t, err, lost)
}
