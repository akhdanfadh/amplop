package messagecontent

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/mail/mailsync"
	"amplop/internal/mail/provider"
)

// The background fetch takes the last 90 days, skips a failure for a day,
// and leaves junk and trash out.
func TestDueFilterAt(t *testing.T) {
	now := time.Date(2026, time.July, 25, 14, 0, 0, 0, time.FixedZone("UTC+2", 2*60*60))

	assert.Equal(t, DueFilter{
		Since:         time.Date(2026, time.April, 26, 12, 0, 0, 0, time.UTC),
		FailedSince:   time.Date(2026, time.July, 24, 12, 0, 0, 0, time.UTC),
		ExcludedRoles: []mailsync.Role{mailsync.RoleJunk, mailsync.RoleTrash},
	}, dueFilterAt(now))
}

// Only an answer about the message itself fails it for good; anything
// else, e.g. a rate limit or a stopped account, may pass.
func TestFailsForGood(t *testing.T) {
	for _, err := range []error{ErrGone, ErrTooLarge, ErrUnreadable, ErrTooManyParts} {
		assert.True(t, failsForGood(fmt.Errorf("fetch message: %w", err)), err)
	}
	for _, err := range []error{
		provider.ErrBusy, connectedaccount.ErrNeedsReconnect, connectedaccount.ErrRefreshFailed,
		ErrMessageNotFound, ErrNotStored, context.DeadlineExceeded, errors.New("store down"),
	} {
		assert.False(t, failsForGood(err), err)
	}
}
