package setup

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"amplop/internal/identity/account"
	"amplop/internal/util/emailaddress"
	"amplop/internal/util/memberid"
	"amplop/internal/util/sensitive"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const testSetupToken = "test-only-setup-token-for-setup-tests"

// setupNow is the time the setup tests' services read.
var setupNow = time.Date(2026, 11, 3, 9, 0, 0, 0, time.UTC)

// setupClock reads setupNow.
func setupClock() time.Time { return setupNow }

type fakeStorage struct {
	state       State
	lockedState *State // state another request committed before our lock
	saved       *Admin
	readErr     error
	writeErr    error
}

func (f *fakeStorage) ReadSetup(context.Context) (State, error) {
	return f.state, f.readErr
}

func (f *fakeStorage) UpdateSetup(_ context.Context, update func(State) (Admin, error)) (account.User, error) {
	if f.lockedState != nil {
		f.state = *f.lockedState
	}

	admin, err := update(f.state)
	if err != nil {
		return account.User{}, err
	}
	if f.writeErr != nil {
		return account.User{}, f.writeErr
	}

	f.saved = &admin
	f.state.AdminExists = true
	return account.User{ID: memberid.From(1), Email: admin.Email, Role: account.RoleAdmin}, nil
}

func TestSetupStatus(t *testing.T) {
	cases := []struct {
		name  string
		token string
		state State
		want  Status
	}{
		{"unconfigured", "", State{}, StatusUnconfigured},
		{"open", testSetupToken, State{}, StatusOpen},
		{"done with token", testSetupToken, State{AdminExists: true}, StatusDone},
		{"done without token", "", State{AdminExists: true}, StatusDone},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			storage := &fakeStorage{state: c.state}

			status, err := New(storage, c.token, setupClock).Status(t.Context())

			require.NoError(t, err)
			assert.Equal(t, c.want, status)
		})
	}
}

func TestSetup(t *testing.T) {
	storage := &fakeStorage{}
	service := New(storage, testSetupToken, setupClock)
	input := Input{
		Token:    sensitive.NewText(testSetupToken),
		Email:    " \tADMIN@Example.COM \t",
		Password: sensitive.NewText("a long setup password"),
	}

	user, err := service.Setup(t.Context(), input)

	require.NoError(t, err)
	assert.Equal(t, account.User{ID: memberid.From(1), Email: "admin@example.com", Role: account.RoleAdmin}, user)
	require.NotNil(t, storage.saved)
	assert.Equal(t, user.Email, storage.saved.Email)
	assert.Equal(t, setupNow, storage.saved.CreatedAt)

	match, err := storage.saved.PasswordHash.Verify(t.Context(), input.Password)
	require.NoError(t, err)
	assert.True(t, match)

	status, err := service.Status(t.Context())
	require.NoError(t, err)
	assert.Equal(t, StatusDone, status)
}

func TestSetupEmail(t *testing.T) {
	storage := &fakeStorage{}
	input := Input{Token: sensitive.NewText(testSetupToken), Email: "Mixed.Case+Tag@Example.COM", Password: sensitive.NewText("a long setup password")}

	user, err := New(storage, testSetupToken, setupClock).Setup(t.Context(), input)

	require.NoError(t, err)
	assert.Equal(t, "mixed.case+tag@example.com", user.Email)
	require.NotNil(t, storage.saved)
	assert.Equal(t, "mixed.case+tag@example.com", storage.saved.Email)
}

func TestSetupInvalidEmail(t *testing.T) {
	storage := &fakeStorage{}
	input := Input{Token: sensitive.NewText(testSetupToken), Email: "Admin <admin@example.com>", Password: sensitive.NewText("a long setup password")}

	user, err := New(storage, testSetupToken, setupClock).Setup(t.Context(), input)

	require.ErrorIs(t, err, emailaddress.ErrInvalid)
	assert.Zero(t, user)
	assert.Nil(t, storage.saved)
}

func TestSetupClaimedWhileHashing(t *testing.T) {
	storage := &fakeStorage{lockedState: &State{AdminExists: true}}
	service := New(storage, testSetupToken, setupClock)

	user, err := service.Setup(t.Context(), Input{
		Token: sensitive.NewText(testSetupToken), Email: "admin@example.com", Password: sensitive.NewText("a long setup password"),
	})

	require.ErrorIs(t, err, ErrDone)
	assert.Zero(t, user)
	assert.Nil(t, storage.saved)
}

func TestSetupRejected(t *testing.T) {
	cases := []struct {
		name       string
		configured string
		submitted  string
		state      State
		err        error
	}{
		{"done before wrong token", testSetupToken, "wrong", State{AdminExists: true}, ErrDone},
		{"done before unconfigured", "", "wrong", State{AdminExists: true}, ErrDone},
		{"unconfigured", "", testSetupToken, State{}, ErrUnconfigured},
		{"wrong token", testSetupToken, strings.Repeat("x", len(testSetupToken)), State{}, ErrTokenInvalid},
		{"empty token", testSetupToken, "", State{}, ErrTokenInvalid},
		{"shorter token", testSetupToken, testSetupToken[:len(testSetupToken)-1], State{}, ErrTokenInvalid},
		{"longer token", testSetupToken, testSetupToken + "x", State{}, ErrTokenInvalid},
		{"token has extra space", testSetupToken, testSetupToken + " ", State{}, ErrTokenInvalid},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			storage := &fakeStorage{state: c.state}
			input := Input{Token: sensitive.NewText(c.submitted), Email: "admin@example.com"}

			user, err := New(storage, c.configured, setupClock).Setup(t.Context(), input)

			require.ErrorIs(t, err, c.err)
			assert.Zero(t, user)
			assert.Nil(t, storage.saved)
		})
	}
}

func TestSetupStorageErrors(t *testing.T) {
	lost := errors.New("connection lost")
	storage := &fakeStorage{readErr: lost}
	service := New(storage, testSetupToken, setupClock)
	input := Input{Token: sensitive.NewText(testSetupToken), Email: "admin@example.com", Password: sensitive.NewText("a long setup password")}

	status, err := service.Status(t.Context())
	require.ErrorIs(t, err, lost)
	assert.Empty(t, status)

	user, err := service.Setup(t.Context(), input)
	require.ErrorIs(t, err, lost)
	assert.Zero(t, user)
	assert.Nil(t, storage.saved)

	storage.readErr = nil
	storage.writeErr = lost
	user, err = service.Setup(t.Context(), input)
	require.ErrorIs(t, err, lost)
	assert.Zero(t, user)
	assert.Nil(t, storage.saved)
}
