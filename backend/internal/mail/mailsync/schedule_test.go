package mailsync

import (
	"context"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/mail/connectedaccount"
)

// completeAccounts returns n complete accounts at position 100.
func completeAccounts(n int) []DueSync {
	due := make([]DueSync, n)
	for i := range due {
		due[i] = DueSync{AccountID: int64(i + 1), Status: StatusComplete, Position: "100"}
	}
	return due
}

// A complete account's probe starts a sync when its position moved, or
// when a failure is recorded, which the poll clears; it confirms the
// account when neither holds. A read that fails starts a sync too, whose
// retries decide what to record, unless a failure is already recorded. A
// stopped account, or a probe the run's budget cut short, says nothing.
func TestScheduleOutcome(t *testing.T) {
	quiet := DueSync{AccountID: 1, Status: StatusComplete, Position: "100"}
	failed := DueSync{AccountID: 1, Status: StatusComplete, Position: "100", Failure: FailureProvider}
	refreshFailed := fmt.Errorf("%w: unavailable", connectedaccount.ErrRefreshFailed)
	for name, tc := range map[string]struct {
		account  DueSync
		position string
		err      error
		budget   error
		outcome  probeOutcome
	}{
		"moved":                         {account: quiet, position: "150", outcome: probeMoved},
		"quiet":                         {account: quiet, position: "100", outcome: probeQuiet},
		"quiet with a failure recorded": {account: failed, position: "100", outcome: probeMoved},
		"stopped":                       {account: quiet, err: errors.Join(errStopped, connectedaccount.ErrDeactivated), outcome: probeUnknown},
		"read failed":                   {account: quiet, err: refreshFailed, outcome: probeMoved},
		"unreadable token":              {account: quiet, err: connectedaccount.ErrTokenUnreadable, outcome: probeMoved},
		"read failed again":             {account: failed, err: refreshFailed, outcome: probeUnknown},
		"cut short":                     {account: quiet, err: context.DeadlineExceeded, budget: context.DeadlineExceeded, outcome: probeUnknown},
	} {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, tc.outcome, outcomeOf(tc.account, tc.position, tc.err, tc.budget))
		})
	}
}

// Many accounts are probed at most probeConcurrency at a time, and every
// one is probed, the ones whose probe says so starting.
//
// DESIGN: The test runs in a testing/synctest bubble, whose Wait returns
// once every other goroutine of the bubble is durably blocked
// (https://pkg.go.dev/testing/synctest): the probes then wait to be
// released and probeAll waits for a free slot, so the count in flight is
// the most probeAll starts, with no sleep that a slow machine could
// outlast.
func TestScheduleConcurrency(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		accounts := completeAccounts(3 * probeConcurrency)
		release := make(chan struct{})
		var mu sync.Mutex
		inFlight, most := 0, 0
		probe := func(_ context.Context, account DueSync) bool {
			mu.Lock()
			inFlight++
			most = max(most, inFlight)
			mu.Unlock()
			<-release
			mu.Lock()
			inFlight--
			mu.Unlock()
			return account.AccountID%2 == 0
		}
		var started []int64
		done := make(chan struct{})
		go func() {
			started = probeAll(t.Context(), accounts, probeConcurrency, probe)
			close(done)
		}()

		synctest.Wait()
		mu.Lock()
		waiting := inFlight
		mu.Unlock()
		close(release)
		<-done

		assert.Equal(t, probeConcurrency, waiting, "the probes begun before the first ended")
		assert.Equal(t, probeConcurrency, most)
		assert.Len(t, started, 3*probeConcurrency/2)
		for _, id := range started {
			assert.Zero(t, id%2, "only the accounts whose probe says so start")
		}
	})
}

// No probe begins once the run's budget ends: the accounts not reached
// wait for the next run.
func TestScheduleBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		accounts := completeAccounts(2 * probeConcurrency)
		var begun atomic.Int64
		probe := func(ctx context.Context, _ DueSync) bool {
			begun.Add(1)
			<-ctx.Done()
			return false
		}
		ctx, cancel := context.WithTimeout(t.Context(), probeBudget)
		defer cancel()

		started := probeAll(ctx, accounts, probeConcurrency, probe)

		assert.Empty(t, started)
		assert.Equal(t, int64(probeConcurrency), begun.Load())
	})
}

// Waiting, running and failed accounts start a sync now; complete ones
// are probed first. A running one starts too, whose run may have ended
// without recording how.
func TestScheduleSplit(t *testing.T) {
	due := []DueSync{
		{AccountID: 1, Status: StatusWaiting},
		{AccountID: 2, Status: StatusRunning},
		{AccountID: 3, Status: StatusFailed, Failure: FailureProvider},
		{AccountID: 4, Status: StatusComplete, Position: "100"},
	}

	started, complete := splitDue(due)

	assert.Equal(t, []int64{1, 2, 3}, started)
	assert.Equal(t, []DueSync{due[3]}, complete)
}

// Each minute's run starts its probes one account further on.
func TestScheduleRotation(t *testing.T) {
	accounts := completeAccounts(3)
	minute := ruleNow.Truncate(time.Minute)
	first := func(at time.Time) int64 { return rotated(accounts, at)[0].AccountID }

	starts := []int64{first(minute), first(minute.Add(time.Minute)), first(minute.Add(2 * time.Minute)), first(minute.Add(3 * time.Minute))}

	assert.ElementsMatch(t, []int64{1, 2, 3}, starts[:3])
	assert.Equal(t, starts[0], starts[3])
	assert.Len(t, rotated(accounts, minute), 3)
	assert.Equal(t, completeAccounts(3), accounts, "the accounts given are left as they were")
}
