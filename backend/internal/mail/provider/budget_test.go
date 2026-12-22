package provider

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/microtime"
)

// A provider call may wait the budget, or less to keep the reserve of the
// caller's own deadline. Time in a synctest bubble moves only when every
// goroutine waits (https://pkg.go.dev/testing/synctest), so the wait read
// is exact and no real time passes.
func TestWithBudget(t *testing.T) {
	for name, c := range map[string]struct {
		deadline time.Duration // 0 for none
		spent    time.Duration
		want     time.Duration
	}{
		"no deadline":           {0, 0, 7 * time.Second},
		"a request on time":     {10 * time.Second, 0, 7 * time.Second},
		"a request begun late":  {10 * time.Second, 2 * time.Second, 5 * time.Second},
		"only the reserve left": {10 * time.Second, 7 * time.Second, 0},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				ctx := t.Context()
				if c.deadline != 0 {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, c.deadline)
					defer cancel()
				}
				time.Sleep(c.spent)
				start := microtime.Now()

				budget, cancel := WithBudget(ctx)
				defer cancel()
				<-budget.Done()

				assert.Equal(t, c.want, microtime.Now().Sub(start))
				assert.ErrorIs(t, budget.Err(), context.DeadlineExceeded)
			})
		})
	}
}

// Only a call the budget itself ended is reported as [ErrBusy], with the
// call's error kept: one whose caller left, whose caller's time ran out
// before the call, that failed by itself, or that a step of amplop's own
// has already named ([ErrOwnStepOutOfTime]) comes back as it was.
func TestBusyIfSpent(t *testing.T) {
	// late wraps the error of a call that waits until budget ends.
	late := func(budget context.Context) error {
		<-budget.Done()
		return fmt.Errorf("get message: %w", budget.Err())
	}
	for name, c := range map[string]struct {
		caller func(t *testing.T) context.Context
		call   func(budget context.Context) error
		busy   bool
	}{
		"too slow, no deadline": {(*testing.T).Context, late, true},
		// net/http fails a read of an answer that stalls with the cause.
		"too slow, midway through the answer": {(*testing.T).Context, func(budget context.Context) error {
			<-budget.Done()
			return fmt.Errorf("read answer: %w", context.Cause(budget))
		}, true},
		"too slow, the reserve kept": {func(t *testing.T) context.Context {
			ctx, cancel := context.WithTimeout(t.Context(), budgetReserve+time.Second)
			t.Cleanup(cancel)
			return ctx
		}, late, true},
		"the caller left": {func(t *testing.T) context.Context {
			ctx, cancel := context.WithCancel(t.Context())
			time.AfterFunc(time.Second, cancel)
			return ctx
		}, late, false},
		"the caller's time was over": {func(t *testing.T) context.Context {
			ctx, cancel := context.WithTimeout(t.Context(), 0)
			t.Cleanup(cancel)
			return ctx
		}, late, false},
		"its own failure": {(*testing.T).Context, func(budget context.Context) error {
			<-budget.Done()
			return errors.New("refused")
		}, false},
		"no failure": {(*testing.T).Context, func(context.Context) error { return nil }, false},
		"a step of amplop's own": {(*testing.T).Context, func(budget context.Context) error {
			return fmt.Errorf("%w: %w", ErrOwnStepOutOfTime, late(budget))
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				budget, cancel := WithBudget(c.caller(t))
				defer cancel()
				err := c.call(budget)

				got := BusyIfSpent(budget, err)

				if !c.busy {
					assert.Equal(t, err, got)
					return
				}
				require.ErrorIs(t, got, ErrBusy)
				assert.ErrorIs(t, got, err)
			})
		})
	}
}

// A step the budget itself ended is named [ErrOwnStepOutOfTime], with the
// step's error kept, and one whose context has no budget, as a job's,
// comes back as it was. [TestBusyIfSpent] holds what else is not the
// budget's doing.
func TestOwnStepOutOfTimeIfSpent(t *testing.T) {
	// late wraps the error of a step that waits until ctx ends.
	late := func(ctx context.Context) error {
		<-ctx.Done()
		return fmt.Errorf("mark account: %w", ctx.Err())
	}
	// budgeted returns caller's context under a budget.
	budgeted := func(caller func(t *testing.T) context.Context) func(t *testing.T) context.Context {
		return func(t *testing.T) context.Context {
			budget, cancel := WithBudget(caller(t))
			t.Cleanup(cancel)
			return budget
		}
	}
	for name, c := range map[string]struct {
		ctx   func(t *testing.T) context.Context
		named bool
	}{
		"too slow, no deadline": {budgeted((*testing.T).Context), true},
		"too slow, the reserve kept": {budgeted(func(t *testing.T) context.Context {
			ctx, cancel := context.WithTimeout(t.Context(), budgetReserve+time.Second)
			t.Cleanup(cancel)
			return ctx
		}), true},
		"no budget on the context": {func(t *testing.T) context.Context {
			ctx, cancel := context.WithTimeout(t.Context(), time.Second)
			t.Cleanup(cancel)
			return ctx
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Given a step that waited until its context ended.
				ctx := c.ctx(t)
				err := late(ctx)

				// When its error is asked about.
				got := OwnStepOutOfTimeIfSpent(ctx, err)

				// Then it is named if a budget ended the wait.
				if !c.named {
					assert.Equal(t, err, got)
					return
				}
				require.ErrorIs(t, got, ErrOwnStepOutOfTime)
				assert.ErrorIs(t, got, err)
			})
		})
	}
}
