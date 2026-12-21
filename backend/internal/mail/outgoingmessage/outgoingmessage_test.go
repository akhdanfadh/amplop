package outgoingmessage

import (
	"errors"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/attemptlimit"
)

// A message is outstanding while it is being sent, and once it ended
// unsent until it is sent again or dismissed.
func TestOutstanding(t *testing.T) {
	copyID := uuid.New()
	dismissed := time.Date(2026, 11, 9, 10, 30, 0, 0, time.UTC)
	tests := []struct {
		name    string
		message Message
		want    bool
	}{
		{"waiting", Message{Status: StatusWaiting}, true},
		{"sending", Message{Status: StatusSending}, true},
		{"sent", Message{Status: StatusSent}, false},
		{"failed", Message{Status: StatusFailed, Failure: FailureRefused}, true},
		{"unknown", Message{Status: StatusUnknown}, true},
		{"failed, sent again", Message{Status: StatusFailed, Failure: FailureRefused, SentAgainAs: &copyID}, false},
		{"unknown, sent again", Message{Status: StatusUnknown, SentAgainAs: &copyID}, false},
		{"failed, dismissed", Message{Status: StatusFailed, Failure: FailureRefused, DismissedAt: &dismissed}, false},
		{"unknown, dismissed", Message{Status: StatusUnknown, DismissedAt: &dismissed}, false},
		{"dismissed, then sent again", Message{Status: StatusFailed, Failure: FailureRefused, DismissedAt: &dismissed, SentAgainAs: &copyID}, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, test.message.Outstanding())
		})
	}
}

// Which actions a message lists, for every status, sent again or
// dismissed or not, with its sending account usable, needing a reconnect,
// holding a token no key opens, or gone, and with Gmail set up or not.
func TestAllowedActions(t *testing.T) {
	copyID := uuid.New()
	dismissedAt := time.Date(2026, 11, 9, 10, 30, 0, 0, time.UTC)
	usable := connectedaccount.Account{Status: connectedaccount.StatusUsable}
	stale := connectedaccount.Account{Status: connectedaccount.StatusNeedsReconnect}
	unreadable := connectedaccount.Account{Status: connectedaccount.StatusTokenUnreadable}
	tests := []struct {
		name    string
		message Message
		// account is the sending account as read now; the zero value once a
		// disconnect deleted it.
		account connectedaccount.Account
		offered bool
		want    []Action
	}{
		{name: "waiting", message: Message{Status: StatusWaiting}, account: usable, offered: true, want: nil},
		{name: "sending", message: Message{Status: StatusSending}, account: usable, offered: true, want: nil},
		{name: "sent", message: Message{Status: StatusSent}, account: usable, offered: true, want: nil},
		{name: "failed", message: Message{Status: StatusFailed, Failure: FailureRefused}, account: usable, offered: true, want: []Action{ActionSendAgain, ActionDismiss}},
		{name: "unknown", message: Message{Status: StatusUnknown}, account: usable, offered: true, want: []Action{ActionSendAgain, ActionDismiss}},
		{name: "Gmail not set up", message: Message{Status: StatusFailed, Failure: FailureGaveUp}, account: usable, offered: false, want: []Action{ActionDismiss}},
		{name: "account needs reconnecting", message: Message{Status: StatusFailed, Failure: FailureNeedsReconnect}, account: stale, offered: true, want: []Action{ActionDismiss}},
		{name: "account's token unreadable", message: Message{Status: StatusFailed, Failure: FailureTokenUnreadable}, account: unreadable, offered: true, want: []Action{ActionDismiss}},
		{name: "account disconnected", message: Message{Status: StatusUnknown}, account: connectedaccount.Account{}, offered: true, want: []Action{ActionDismiss}},
		{name: "sent again", message: Message{Status: StatusUnknown, SentAgainAs: &copyID}, account: usable, offered: true, want: []Action{ActionSendAgain}},
		{name: "sent again, account needs reconnecting", message: Message{Status: StatusFailed, SentAgainAs: &copyID}, account: stale, offered: true, want: []Action{ActionSendAgain}},
		{name: "sent again, Gmail not set up", message: Message{Status: StatusFailed, SentAgainAs: &copyID}, account: usable, offered: false, want: nil},
		{name: "dismissed", message: Message{Status: StatusFailed, Failure: FailureRefused, DismissedAt: &dismissedAt}, account: usable, offered: true, want: []Action{ActionSendAgain}},
		{name: "dismissed, Gmail not set up", message: Message{Status: StatusUnknown, DismissedAt: &dismissedAt}, account: usable, offered: false, want: nil},
		{name: "waiting, Gmail not set up", message: Message{Status: StatusWaiting}, account: usable, offered: false, want: nil},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			assert.Equal(t, test.want, allowedActions(test.message, test.account, test.offered))
		})
	}
}

// Each window refuses the attempt past its limit, saying how long until
// the earliest attempt it counts leaves it; under both, the message is
// built from the sender, dated now.
func TestNewMessageThrottled(t *testing.T) {
	now := time.Date(2026, 11, 9, 10, 30, 0, 0, time.UTC)
	sender := Sender{ConnectedAccountID: 5, Email: "me@gmail.com"}
	// attempts returns n attempts made age before now.
	attempts := func(n int, age time.Duration) []time.Time {
		times := make([]time.Time, n)
		for i := range times {
			times[i] = now.Add(-age)
		}
		return times
	}
	cases := []struct {
		name     string
		attempts []time.Time
		wait     time.Duration
	}{
		{"under both windows", append(attempts(shortSendLimit.Max-1, time.Minute), attempts(longSendLimit.Max-shortSendLimit.Max, time.Hour)...), 0},
		{"short window full", attempts(shortSendLimit.Max, 5*time.Minute), 10 * time.Minute},
		{"long window full", attempts(longSendLimit.Max, 2*time.Hour), 22 * time.Hour},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			next, err := newMessage(sender, c.attempts, now, testContent())

			if c.wait == 0 {
				require.NoError(t, err)
				assert.Equal(t, "me@gmail.com", next.From)
				assert.Equal(t, now, next.CreatedAt)
				return
			}
			require.ErrorIs(t, err, ErrThrottled)
			refusal, ok := errors.AsType[*attemptlimit.Error](err)
			require.True(t, ok)
			assert.Equal(t, c.wait, refusal.Wait)
		})
	}
}
