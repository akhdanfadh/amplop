package mailsync

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/connectedaccount"
	"amplop/internal/util/microtime"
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
// stopped account, or a probe the pass's budget cut short, says nothing.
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

// No probe begins once the pass's budget ends: the accounts not reached
// wait for a later run.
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

// dueStorage is a [Storage] that lists due as its due accounts once release
// closes, or fails with ctx's error when that ends first, as it always does
// while release is nil. It counts the reads.
type dueStorage struct {
	Storage
	due     []DueSync
	release chan struct{}
	reads   atomic.Int64
}

func (s *dueStorage) DueSyncs(ctx context.Context, _ time.Time) ([]DueSync, error) {
	s.reads.Add(1)
	select {
	case <-s.release:
		return s.due, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// answeringStorage returns a [dueStorage] that lists due at once.
func answeringStorage(due ...DueSync) *dueStorage {
	release := make(chan struct{})
	close(release)
	return &dueStorage{due: due, release: release}
}

// Runs of the schedule that overlap share one pass and its answer.
//
// DESIGN: In a testing/synctest bubble, Wait returns once every run is
// blocked, the first in its read and the others on it, so none can come
// late and make a second pass.
func TestScheduleShared(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a pass held in its read.
		const runs = 3
		storage := &dueStorage{due: []DueSync{{AccountID: 1, Status: StatusWaiting}}, release: make(chan struct{})}
		syncs := New(storage, nil, nil, nil, microtime.Now, nil)
		var due [runs][]int64
		var errs [runs]error
		done := make(chan struct{}, runs)

		// When several runs ask at once, and then the read is answered.
		for i := range runs {
			go func() {
				due[i], errs[i] = syncs.Due(t.Context())
				done <- struct{}{}
			}()
		}
		synctest.Wait()
		close(storage.release)
		for range runs {
			<-done
		}

		// Then one read served them all, each with its answer.
		assert.Equal(t, int64(1), storage.reads.Load())
		for i := range runs {
			require.NoError(t, errs[i])
			assert.Equal(t, []int64{1}, due[i])
		}
	})
}

// Runs that overlap share a failed pass too, so none reads again by itself.
func TestScheduleSharedFailure(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a database that never answers.
		storage := &dueStorage{}
		syncs := New(storage, nil, nil, nil, microtime.Now, nil)

		// When several runs ask at once.
		errs := make(chan error, 3)
		for range cap(errs) {
			go func() {
				_, err := syncs.Due(t.Context())
				errs <- err
			}()
		}

		// Then each gets the error of the one read.
		for range cap(errs) {
			require.ErrorIs(t, <-errs, context.DeadlineExceeded)
		}
		assert.Equal(t, int64(1), storage.reads.Load())
	})
}

// A pass whose database gives no answer ends within probeBudget, so the
// next minute's run does not join it.
func TestScheduleReadBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a database that never answers.
		syncs := New(&dueStorage{}, nil, nil, nil, microtime.Now, nil)
		began := microtime.Now()

		// When a run asks.
		_, err := syncs.Due(t.Context())

		// Then it fails once the budget ends, before the next minute's run.
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, probeBudget, microtime.Now().Sub(began))
		assert.Less(t, probeBudget, time.Minute)
	})
}

// heldAccounts is a [connectedaccount.Storage] that notes each account
// read, and fails the read once release closes or its ctx ends; while
// release is nil, only its ctx ends it.
type heldAccounts struct {
	connectedaccount.Storage
	mu      sync.Mutex
	begun   []int64
	release chan struct{}
}

func (s *heldAccounts) ReadConnectedAccountAccess(ctx context.Context, id int64) (connectedaccount.AccessState, error) {
	s.mu.Lock()
	s.begun = append(s.begun, id)
	s.mu.Unlock()
	select {
	case <-s.release:
		return connectedaccount.AccessState{}, errors.New("unreadable")
	case <-ctx.Done():
		return connectedaccount.AccessState{}, ctx.Err()
	}
}

// configuredProvider is a [connectedaccount.Connector] that is set up.
type configuredProvider struct{ connectedaccount.Connector }

func (configuredProvider) Configured() bool { return true }

// The read of the due accounts and the probes share one probeBudget. When
// it ends, the accounts that need no probe still start, and one whose
// probe it cut short waits for a later run.
func TestSchedulePassBudget(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given an account whose probe hangs, after a read that leaves it
		// less than its own probeTimeout, so only the budget can end it.
		storage := &dueStorage{
			due: []DueSync{
				{AccountID: 1, Status: StatusWaiting},
				{AccountID: 2, Status: StatusComplete, Position: "100"},
			},
			release: make(chan struct{}),
		}
		time.AfterFunc(probeBudget-probeTimeout/2, func() { close(storage.release) })
		accounts := connectedaccount.New(&heldAccounts{}, nil, configuredProvider{}, microtime.Now)
		syncs := New(storage, accounts, nil, nil, microtime.Now, nil)
		began := microtime.Now()

		// When a run asks.
		due, err := syncs.Due(t.Context())

		// Then it answers with the other account once the budget ends.
		require.NoError(t, err)
		assert.Equal(t, []int64{1}, due)
		assert.Equal(t, probeBudget, microtime.Now().Sub(began))
	})
}

// A pass probes at most probeConcurrency accounts at once, from the one its
// minute picks, and answers in ID order.
func TestSchedulePassProbes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given more accounts than one pass probes at once, in a minute that
		// starts at the sixth, whose reads fail, so each starts a sync.
		const start = 5
		complete := completeAccounts(2 * probeConcurrency)
		minute := time.Unix(0, 0).Add(time.Duration(len(complete)+start) * time.Minute)
		reads := &heldAccounts{release: make(chan struct{})}
		accounts := connectedaccount.New(reads, nil, configuredProvider{}, microtime.Now)
		syncs := New(answeringStorage(complete...), accounts, nil, nil, func() time.Time { return minute }, nil)

		// When a run asks, and the reads end once no more begin.
		var due []int64
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			due, err = syncs.Due(t.Context())
		}()
		synctest.Wait()
		reads.mu.Lock()
		first := slices.Clone(reads.begun)
		reads.mu.Unlock()
		close(reads.release)
		<-done

		// Then the first reads were probeConcurrency from the sixth on, and
		// every account is in the answer, in order.
		require.NoError(t, err)
		want := make([]int64, probeConcurrency)
		for i := range want {
			want[i] = complete[start+i].AccountID
		}
		assert.ElementsMatch(t, want, first)
		assert.Len(t, due, len(complete))
		assert.IsIncreasing(t, due)
	})
}

// A run cancelled during its probes, e.g. as its worker stops, fails
// rather than answer with only the accounts found so far.
func TestScheduleCancelled(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a pass with one account to start, whose other's probe hangs.
		accounts := connectedaccount.New(&heldAccounts{}, nil, configuredProvider{}, microtime.Now)
		storage := answeringStorage(
			DueSync{AccountID: 1, Status: StatusWaiting},
			DueSync{AccountID: 2, Status: StatusComplete, Position: "100"},
		)
		syncs := New(storage, accounts, nil, nil, microtime.Now, nil)
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		var due []int64
		var err error
		done := make(chan struct{})
		go func() {
			defer close(done)
			due, err = syncs.Due(ctx)
		}()
		// The read takes no time, so by now the probe is what the pass waits for.
		time.Sleep(probeTimeout / 2)

		// When the run is cancelled.
		cancel()
		<-done

		// Then it fails.
		require.ErrorIs(t, err, context.Canceled)
		assert.Nil(t, due)
	})
}
