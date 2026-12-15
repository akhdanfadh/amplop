package members

import (
	"context"
	"errors"
	"maps"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/identity/account"
	"amplop/internal/util/memberid"
)

var membersNow = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

var (
	membersAdminID  = memberid.From(1)
	membersMemberID = memberid.From(2)
)

// memberStorage keeps members in memory. A member missing from it is an
// unknown account.
type memberStorage struct {
	members map[memberid.ID]Member
	actors  []memberid.ID // the actor of each saved change
	times   []time.Time   // the time of each saved change
	err     error         // returned instead of reading or saving
}

func (s *memberStorage) ReadMembers(context.Context) ([]Member, error) {
	if s.err != nil {
		return nil, s.err
	}
	members := make([]Member, 0, len(s.members))
	for _, member := range s.members {
		members = append(members, member)
	}
	return members, nil
}

func (s *memberStorage) UpdateMember(_ context.Context, actorID, memberID memberid.ID, update func(State) (Change, error)) (Member, error) {
	member, ok := s.members[memberID]
	if !ok {
		return Member{}, account.ErrUserNotFound
	}
	change, err := update(member.State)
	if err != nil {
		return Member{}, err
	}
	if s.err != nil {
		return Member{}, s.err
	}
	switch change.Action {
	case ActionDeactivate:
		member.DeactivatedAt = &change.At
	case ActionReactivate:
		member.DeactivatedAt = nil
	default:
		return member, nil
	}
	s.members[memberID] = member
	s.actors = append(s.actors, actorID)
	s.times = append(s.times, change.At)
	return member, nil
}

// newMembers returns storage holding the administrator and an active
// member with [membersMemberID], and the service using it with its clock
// at [membersNow].
func newMembers() (*memberStorage, *Service) {
	storage := &memberStorage{members: map[memberid.ID]Member{
		membersAdminID:  {State: State{User: account.User{ID: membersAdminID, Email: "admin@example.com", Role: account.RoleAdmin}}},
		membersMemberID: {State: State{User: account.User{ID: membersMemberID, Email: "member@example.com", Role: account.RoleMember}}},
	}}
	return storage, New(storage, func() time.Time { return membersNow })
}

// Deactivating a member saves the time it happened, in UTC, by the acting
// administrator, and returns the updated member.
func TestMembersDeactivate(t *testing.T) {
	storage, members := newMembers()
	members.now = func() time.Time { return membersNow.In(time.FixedZone("UTC+7", 7*60*60)) }

	member, err := members.Deactivate(t.Context(), membersAdminID, membersMemberID)
	require.NoError(t, err)

	assert.Equal(t, &membersNow, member.DeactivatedAt)
	assert.Equal(t, storage.members[membersMemberID], member)
	assert.Equal(t, []memberid.ID{membersAdminID}, storage.actors)
}

// Deactivating a deactivated member succeeds and keeps the first time, so
// a retried request changes nothing.
func TestMembersDeactivateRepeated(t *testing.T) {
	storage, members := newMembers()
	earlier := membersNow.Add(-time.Hour)
	member := storage.members[membersMemberID]
	member.DeactivatedAt = &earlier
	storage.members[membersMemberID] = member

	got, err := members.Deactivate(t.Context(), membersAdminID, membersMemberID)
	require.NoError(t, err)

	assert.Equal(t, member, got)
	assert.Empty(t, storage.actors)
}

// Reactivating a deactivated member clears the time, by the acting
// administrator, at the time it happened.
func TestMembersReactivate(t *testing.T) {
	storage, members := newMembers()
	earlier := membersNow.Add(-time.Hour)
	member := storage.members[membersMemberID]
	member.DeactivatedAt = &earlier
	storage.members[membersMemberID] = member

	got, err := members.Reactivate(t.Context(), membersAdminID, membersMemberID)
	require.NoError(t, err)

	assert.Nil(t, got.DeactivatedAt)
	assert.Equal(t, storage.members[membersMemberID], got)
	assert.Equal(t, []memberid.ID{membersAdminID}, storage.actors)
	assert.Equal(t, []time.Time{membersNow}, storage.times)
}

// Reactivating an active member succeeds and changes nothing.
func TestMembersReactivateActive(t *testing.T) {
	storage, members := newMembers()

	got, err := members.Reactivate(t.Context(), membersAdminID, membersMemberID)
	require.NoError(t, err)

	assert.Equal(t, storage.members[membersMemberID], got)
	assert.Empty(t, storage.actors)
}

// Neither change applies to an administrator, the actor included, or to an
// unknown account, and a refused change saves nothing.
func TestMembersRefused(t *testing.T) {
	storage, members := newMembers()
	storage.members[memberid.From(3)] = Member{State: State{User: account.User{ID: memberid.From(3), Email: "other-admin@example.com", Role: account.RoleAdmin}}}
	before := maps.Clone(storage.members)

	for _, c := range []struct {
		name     string
		memberID memberid.ID
		want     error
	}{
		{"self", membersAdminID, ErrAdminTarget},
		{"other administrator", memberid.From(3), ErrAdminTarget},
		{"unknown", memberid.From(99), account.ErrUserNotFound},
	} {
		for _, change := range []struct {
			name string
			call func(context.Context, memberid.ID, memberid.ID) (Member, error)
		}{
			{"deactivate", members.Deactivate},
			{"reactivate", members.Reactivate},
		} {
			t.Run(c.name+" "+change.name, func(t *testing.T) {
				_, err := change.call(t.Context(), membersAdminID, c.memberID)
				require.ErrorIs(t, err, c.want)
			})
		}
	}

	assert.Equal(t, before, storage.members)
	assert.Empty(t, storage.actors)
}

// The actions offered are the ones [Service.Deactivate] and
// [Service.Reactivate] accept, a change to nothing included.
func TestMemberAllowedActions(t *testing.T) {
	deactivated := membersNow
	for _, c := range []struct {
		name  string
		state State
		want  []Action
	}{
		{"active member", State{User: account.User{Role: account.RoleMember}}, []Action{ActionDeactivate, ActionReactivate}},
		{"deactivated member", State{User: account.User{Role: account.RoleMember}, DeactivatedAt: &deactivated}, []Action{ActionDeactivate, ActionReactivate}},
		{"administrator", State{User: account.User{Role: account.RoleAdmin}}, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, c.state.AllowedActions())
		})
	}
}

// The list is what storage reads.
func TestMembersList(t *testing.T) {
	storage, members := newMembers()
	storage.members = map[memberid.ID]Member{membersMemberID: storage.members[membersMemberID]}

	got, err := members.List(t.Context())
	require.NoError(t, err)

	assert.Equal(t, []Member{storage.members[membersMemberID]}, got)
}

// A storage failure reaches the caller unchanged.
func TestMembersStorageFailure(t *testing.T) {
	storage, members := newMembers()
	lost := errors.New("database unavailable")
	storage.err = lost

	_, err := members.List(t.Context())
	require.ErrorIs(t, err, lost)
	_, err = members.Deactivate(t.Context(), membersAdminID, membersMemberID)
	require.ErrorIs(t, err, lost)
	_, err = members.Reactivate(t.Context(), membersAdminID, membersMemberID)
	require.ErrorIs(t, err, lost)
}
