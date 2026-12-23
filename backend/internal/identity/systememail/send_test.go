package systememail

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Nothing saved refuses any send, and settings that have not passed a test
// refuse only a send that requires tested ones. Each error comes with the
// revision of the settings read, none when nothing is saved.
func TestCheckSettings(t *testing.T) {
	tested := time.Date(2026, 11, 3, 12, 0, 0, 0, time.UTC)
	for _, c := range []struct {
		name          string
		saved         *Record
		requireTested bool
		revision      int64
		want          error
	}{
		{"nothing saved", nil, false, 0, ErrNotConfigured},
		{"nothing saved, tested required", nil, true, 0, ErrNotConfigured},
		{"untested", &Record{Revision: 3}, false, 3, nil},
		{"untested, tested required", &Record{Revision: 3}, true, 3, ErrNotTested},
		{"tested, tested required", &Record{TestedAt: &tested, Revision: 3}, true, 3, nil},
	} {
		t.Run(c.name, func(t *testing.T) {
			revision, err := CheckSettings(c.saved, c.requireTested)

			assert.Equal(t, c.want, err)
			assert.Equal(t, c.revision, revision)
		})
	}
}

// A private message's [SendError] leaves [Service.Send] without the
// server's reply, keeping its step, code and flags, while a caller's
// cancellation keeps only its context error, and any other message's error
// and any other error are returned as they are.
func TestWithheld(t *testing.T) {
	reply := errors.New("550 <kate@example.org> unknown: https://example.com/reset?token=secret")
	refused := &SendError{Reason: ReasonRecipient, Code: "550 5.1.1", Err: reply, Unconfirmed: true, Permanent: true}
	canceled := &SendError{Reason: ReasonConnect, Err: fmt.Errorf("dial: %w", context.Canceled), Unconfirmed: true}
	timedOut := &SendError{Reason: ReasonTimeout, Err: fmt.Errorf("waiting: %w", context.DeadlineExceeded), Unconfirmed: true}
	other := errors.New("unsafe input")

	got := withheld(refused, true)

	var failed *SendError
	require.ErrorAs(t, got, &failed)
	assert.Equal(t, &SendError{Reason: ReasonRecipient, Code: "550 5.1.1", Err: errReplyWithheld, Unconfirmed: true, Permanent: true}, failed)
	assert.NotContains(t, got.Error(), "token")
	assert.Same(t, reply, refused.Err, "the sender's error is not changed")
	assert.Same(t, refused, withheld(refused, false))
	require.ErrorAs(t, withheld(canceled, true), &failed)
	assert.Equal(t, &SendError{Reason: ReasonConnect, Err: context.Canceled, Unconfirmed: true}, failed)
	require.ErrorAs(t, withheld(timedOut, true), &failed)
	assert.Equal(t, &SendError{Reason: ReasonTimeout, Err: context.DeadlineExceeded, Unconfirmed: true}, failed)
	assert.Same(t, other, withheld(other, true))
	assert.NoError(t, withheld(nil, true))
}

func TestTruncate(t *testing.T) {
	assert.Equal(t, "short", truncate("short", 10))
	assert.Equal(t, "abc…", truncate("abcdef", 3))
	assert.Equal(t, "a…", truncate("aé", 2), "a split character is dropped")
}
