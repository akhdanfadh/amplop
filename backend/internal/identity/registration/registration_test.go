package registration

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/memberid"
)

type memoryStorage struct {
	record Record
	saves  []save // one per committed save
	err    error
}

type save struct {
	actorID memberid.ID
	state   State
	at      time.Time
}

func (m *memoryStorage) ReadRegistration(context.Context) (Record, error) {
	return m.record, m.err
}

func (m *memoryStorage) UpdateRegistration(_ context.Context, actorID memberid.ID, update func(Record) (StateChange, error)) error {
	if m.err != nil {
		return m.err
	}
	change, err := update(m.record)
	if err != nil {
		return err
	}
	if change.State == "" {
		return nil
	}
	m.record.State = change.State
	m.saves = append(m.saves, save{actorID: actorID, state: change.State, at: change.At})
	return nil
}

// adminID is the administrator saving the setting in these tests.
var adminID = memberid.From(7)

func TestSettings(t *testing.T) {
	for _, c := range []struct {
		name   string
		record Record
		want   Settings
	}{
		{"closed", Record{State: StateClosed}, Settings{Status: StatusClosed, AllowedActions: []Action{ActionClose}}},
		{"closed with tested system email", Record{State: StateClosed, SystemEmail: testedEmail}, Settings{Status: StatusClosed, SystemEmailTested: true, AllowedActions: []Action{ActionOpen, ActionClose}}},
		{"open", Record{State: StateOpen, SystemEmail: testedEmail}, Settings{Status: StatusOpen, SystemEmailTested: true, AllowedActions: []Action{ActionOpen, ActionClose}}},
		// New system email settings clear the tested time; registration
		// waits for a pass instead of closing behind the administrator.
		{"open without tested system email", Record{State: StateOpen}, Settings{Status: StatusPaused, AllowedActions: []Action{ActionClose}}},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := NewService(&memoryStorage{record: c.record}, func() time.Time { return testNow })

			settings, err := service.Settings(t.Context())

			require.NoError(t, err)
			assert.Equal(t, c.want, settings)
		})
	}
}

func TestSettingsStorageError(t *testing.T) {
	lost := errors.New("connection lost")
	service := NewService(&memoryStorage{err: lost}, func() time.Time { return testNow })

	_, err := service.Settings(t.Context())

	require.ErrorIs(t, err, lost)
}

func TestSave(t *testing.T) {
	for _, c := range []struct {
		name    string
		current Record
		state   State
		want    Settings
		saves   []save
	}{
		{"open", Record{State: StateClosed, SystemEmail: testedEmail}, StateOpen, Settings{Status: StatusOpen, SystemEmailTested: true, AllowedActions: []Action{ActionOpen, ActionClose}}, []save{{actorID: adminID, state: StateOpen, at: testNow}}},
		{"close", Record{State: StateOpen, SystemEmail: testedEmail}, StateClosed, Settings{Status: StatusClosed, SystemEmailTested: true, AllowedActions: []Action{ActionOpen, ActionClose}}, []save{{actorID: adminID, state: StateClosed, at: testNow}}},
		// Closing needs no tested system email, so an administrator can always stop a
		// paused registration.
		{"close while paused", Record{State: StateOpen}, StateClosed, Settings{Status: StatusClosed, AllowedActions: []Action{ActionClose}}, []save{{actorID: adminID, state: StateClosed, at: testNow}}},
		// The state already saved is kept, and nothing is recorded.
		{"open again", Record{State: StateOpen, SystemEmail: testedEmail}, StateOpen, Settings{Status: StatusOpen, SystemEmailTested: true, AllowedActions: []Action{ActionOpen, ActionClose}}, nil},
		{"open while paused", Record{State: StateOpen}, StateOpen, Settings{Status: StatusPaused, AllowedActions: []Action{ActionClose}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			storage := &memoryStorage{record: c.current}
			service := NewService(storage, func() time.Time { return testNow })

			settings, err := service.Save(t.Context(), adminID, c.state)

			require.NoError(t, err)
			assert.Equal(t, c.want, settings)
			assert.Equal(t, c.saves, storage.saves, "a save that changes the state is recorded with its administrator and time")
		})
	}
}

func TestSaveRefused(t *testing.T) {
	lost := errors.New("connection lost")
	for _, c := range []struct {
		name    string
		storage *memoryStorage
		state   State
		want    error
	}{
		{"open without tested system email", &memoryStorage{record: Record{State: StateClosed}}, StateOpen, ErrSystemEmailNotTested},
		{"unknown state", &memoryStorage{record: Record{State: StateClosed, SystemEmail: testedEmail}}, State("ajar"), errState},
		{"storage error", &memoryStorage{err: lost}, StateClosed, lost},
	} {
		t.Run(c.name, func(t *testing.T) {
			service := NewService(c.storage, func() time.Time { return testNow })

			_, err := service.Save(t.Context(), adminID, c.state)

			require.ErrorIs(t, err, c.want)
			assert.Empty(t, c.storage.saves)
		})
	}
}
