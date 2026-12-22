package mailsync

import (
	"errors"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/provider"
)

// How a step's error ends a sync, and the failure it records: one that
// waits for the member, one with nothing left to record, one that fails at
// once, one a full sync mends, and any other, which is retried.
func TestEndingOf(t *testing.T) {
	googleDown := errors.New("google unavailable")
	databaseDown := errors.New("database unavailable")
	for name, tc := range map[string]struct {
		err     error
		ending  Ending
		failure Failure
	}{
		"needs reconnecting":    {err: connectedaccount.ErrNeedsReconnect, ending: EndingWait, failure: FailureInternal},
		"deactivated":           {err: connectedaccount.ErrDeactivated, ending: EndingWait, failure: FailureInternal},
		"disconnected":          {err: connectedaccount.ErrNotFound, ending: EndingGone, failure: FailureInternal},
		"no sync state":         {err: ErrNotFound, ending: EndingGone, failure: FailureInternal},
		"superseded":            {err: ErrSuperseded, ending: EndingGone, failure: FailureInternal},
		"unreadable token":      {err: fmt.Errorf("%w: no key", connectedaccount.ErrTokenUnreadable), ending: EndingFail, failure: FailureTokenUnreadable},
		"position expired":      {err: providerFailed("read changes", ErrPositionExpired), ending: EndingResync, failure: FailureProvider},
		"token endpoint failed": {err: fmt.Errorf("%w: %w", connectedaccount.ErrRefreshFailed, googleDown), ending: EndingRetry, failure: FailureProvider},
		"provider busy":         {err: providerFailed("list messages", provider.ErrBusy), ending: EndingRetry, failure: FailureProvider},
		"provider refused":      {err: providerFailed("list messages", googleDown), ending: EndingRetry, failure: FailureProvider},
		"storage failed":        {err: databaseDown, ending: EndingRetry, failure: FailureInternal},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.ending, EndingOf(tc.err))
			assert.Equal(t, tc.failure, FailureOf(tc.err))
		})
	}
}

// Recording how a sync ended is quiet when a newer sync took over or the
// account went, and fails on any other error.
func TestEndedQuietly(t *testing.T) {
	databaseDown := errors.New("database unavailable")
	for name, tc := range map[string]struct {
		err, want error
	}{
		"recorded":   {},
		"superseded": {err: fmt.Errorf("end: %w", ErrSuperseded)},
		"gone":       {err: ErrNotFound},
		"failed":     {err: databaseDown, want: databaseDown},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.want, endedQuietly(tc.err))
		})
	}
}
