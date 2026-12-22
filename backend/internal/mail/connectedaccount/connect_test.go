package connectedaccount

import (
	"context"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// A grant amplop can use has a refresh token, Gmail access, and an email
// Google vouches for. The Google emulator's consent page grants every
// permission, so this table is what holds the unticked Gmail access.
func TestValidateGrant(t *testing.T) {
	usable := Grant{RefreshToken: sensitive.NewText("refresh-1"), EmailVerified: true, GmailGranted: true}
	cases := []struct {
		name  string
		grant func(Grant) Grant
		want  error
	}{
		{"usable", func(g Grant) Grant { return g }, nil},
		{"no refresh token", func(g Grant) Grant { g.RefreshToken = sensitive.Text{}; return g }, errNoGrantToken},
		{"gmail not granted", func(g Grant) Grant { g.GmailGranted = false; return g }, ErrGmailNotGranted},
		{"email not verified", func(g Grant) Grant { g.EmailVerified = false; return g }, ErrEmailNotVerified},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, validateGrant(tc.grant(usable)))
		})
	}
}

// The mailbox Gmail reports must be the account the ID token names,
// compared as amplop spells an address, so letter case alone does not
// differ.
//
// NOTE: the Google emulator gives every account a mailbox, so no test
// plays the step of Finish that passes the connector's ErrNoGmail on; the
// connector's own tests hold that Gmail's answer becomes it.
func TestValidateProfile(t *testing.T) {
	alex := Identity{Subject: "100000000000000000001", Email: "alex@example.com"}
	cases := []struct {
		name    string
		mailbox string
		want    error
	}{
		{"same", "alex@example.com", nil},
		{"letter case", "Alex@Example.com", nil},
		{"another mailbox", "blair@example.com", errProfileMailbox},
		{"not an address", "alex", errGoogleEmail},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, validateProfile(alex, Profile{Email: tc.mailbox}))
		})
	}
}

// A state works only for the member and the session that started it, and
// only before it expires.
func TestCheckState(t *testing.T) {
	started := time.Date(2026, 12, 1, 9, 0, 0, 0, time.UTC)
	member, session := memberid.From(7), uuid.New()
	state := ConnectState{UserID: member, SessionID: session, ExpiresAt: started.Add(StateLifetime)}
	cases := []struct {
		name    string
		userID  memberid.ID
		session uuid.UUID
		now     time.Time
		want    error
	}{
		{"its session", member, session, started, nil},
		{"just before expiry", member, session, state.ExpiresAt.Add(-time.Nanosecond), nil},
		{"at expiry", member, session, state.ExpiresAt, ErrStateInvalid},
		{"another session", member, uuid.New(), started, ErrStateInvalid},
		{"another member", memberid.From(8), session, started, ErrStateInvalid},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, checkState(state, tc.userID, tc.session, tc.now))
		})
	}
}

// unreachedStorage is a [Storage] a start must not reach: a saved state
// fails t.
type unreachedStorage struct {
	Storage
	t *testing.T
}

func (s unreachedStorage) InsertConnectState(context.Context, memberid.ID, uuid.UUID, int64, func([]time.Time) (NewConnectState, error)) error {
	s.t.Error("the start reached storage")
	return nil
}

// unreachedConnector is a configured [Connector] a start must not reach: a
// consent page asked of it fails t.
type unreachedConnector struct {
	Connector
	t *testing.T
}

func (unreachedConnector) Configured() bool { return true }

func (c unreachedConnector) AuthCodeURL(_, _ sensitive.Text) string {
	c.t.Error("the start reached the provider")
	return ""
}

// A start without a session is its caller's mistake, and is refused as one
// before anything is saved. Storage would find no such session and call it
// ended, which signs the member out of the one they have.
func TestStartWithoutSession(t *testing.T) {
	// Given a service with a configured connector.
	service := New(unreachedStorage{t: t}, nil, unreachedConnector{t: t}, microtime.Now)

	// When a start names no session.
	_, err := service.Start(t.Context(), memberid.From(7), uuid.UUID{}, 0)

	// Then it is refused.
	require.ErrorIs(t, err, errNoSession)
}
