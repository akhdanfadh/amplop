package conversation

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider"
)

// Taking a token failed: an account gone refuses its threads as not
// found, one whose grant ended as needing a reconnect, and a refresh that
// failed, or a step of amplop's own that ran out of the provider budget, as
// failed; any other error fails the action.
func TestTokenReason(t *testing.T) {
	for name, c := range map[string]struct {
		err     error
		want    Reason
		refused bool
	}{
		"none":                        {nil, "", false},
		"account gone":                {connectedaccount.ErrNotFound, ReasonNotFound, true},
		"account deactivated":         {connectedaccount.ErrDeactivated, ReasonNotFound, true},
		"grant ended":                 {connectedaccount.ErrNeedsReconnect, ReasonNeedsReconnect, true},
		"token unreadable":            {connectedaccount.ErrTokenUnreadable, ReasonNeedsReconnect, true},
		"refresh failed":              {connectedaccount.ErrRefreshFailed, ReasonFailed, true},
		"credential changed":          {connectedaccount.ErrCredentialChanged, ReasonFailed, true},
		"out of time":                 {fmt.Errorf("%w: %w", provider.ErrOwnStepOutOfTime, context.DeadlineExceeded), ReasonFailed, true},
		"a deadline of another cause": {context.DeadlineExceeded, "", false},
		"wrapped":                     {fmt.Errorf("token: %w", connectedaccount.ErrNeedsReconnect), ReasonNeedsReconnect, true},
		"another error":               {errors.New("database down"), "", false},
	} {
		t.Run(name, func(t *testing.T) {
			reason, refused := tokenReason(c.err)

			assert.Equal(t, c.want, reason)
			assert.Equal(t, c.refused, refused)
		})
	}
}

// An account gone, or whose member must reconnect it, asks nothing of the
// operator, so the line is info; a token no key opens and a failed refresh
// are warnings.
func TestStopLevel(t *testing.T) {
	for name, c := range map[string]struct {
		err  error
		want slog.Level
	}{
		"account gone":        {connectedaccount.ErrNotFound, slog.LevelInfo},
		"account deactivated": {connectedaccount.ErrDeactivated, slog.LevelInfo},
		"grant ended":         {connectedaccount.ErrNeedsReconnect, slog.LevelInfo},
		"token unreadable":    {connectedaccount.ErrTokenUnreadable, slog.LevelWarn},
		"refresh failed":      {connectedaccount.ErrRefreshFailed, slog.LevelWarn},
	} {
		t.Run(name, func(t *testing.T) {
			// When
			level := stopLevel(c.err)

			// Then
			assert.Equal(t, c.want, level)
		})
	}
}

// An update the provider answers without a version is written at the
// account's version read before the calls; one with a version keeps its
// own.
func TestVersioned(t *testing.T) {
	updates := []mailsync.MessageUpdate{
		{ProviderID: "unversioned"},
		{ProviderID: "versioned", Version: 9},
	}

	got := versioned(updates, 5)

	assert.Equal(t, []mailsync.MessageUpdate{
		{ProviderID: "unversioned", Version: 5},
		{ProviderID: "versioned", Version: 9},
	}, got)
	assert.Zero(t, updates[0].Version, "the caller's updates stay as they were")
}

// A thread's own result: a change made, or kept in part before the
// provider failed, is written; a thread the provider no longer has is not
// found; any other failure is failed.
func TestThreadResult(t *testing.T) {
	kept := []mailsync.MessageUpdate{{ProviderID: "m1", Flagged: true}}
	for name, c := range map[string]struct {
		changed []mailsync.MessageUpdate
		err     error
		result  threadResult
		written []mailsync.MessageUpdate
		reason  Reason
	}{
		"changed":                  {kept, nil, resultChanged, kept, ""},
		"nothing to change":        {nil, nil, resultChanged, nil, ""},
		"partly changed":           {kept, errors.New("gmail: 500"), resultPartly, kept, ""},
		"partly, then gone":        {kept, fmt.Errorf("thread: %w", ErrNotFound), resultPartly, kept, ""},
		"gone":                     {nil, fmt.Errorf("thread: %w", ErrNotFound), resultNotFound, nil, ReasonNotFound},
		"failed":                   {nil, errors.New("gmail: 400"), resultFailed, nil, ReasonFailed},
		"out of time at the start": {nil, context.DeadlineExceeded, resultFailed, nil, ReasonFailed},
	} {
		t.Run(name, func(t *testing.T) {
			result := resultOf(c.changed, c.err)
			written, reason := result.written(c.changed)

			assert.Equal(t, c.result, result)
			assert.Equal(t, c.written, written)
			assert.Equal(t, c.reason, reason)
		})
	}
}
