package provider

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// budgetLength is how long the calls made with a context [WithBudget]
	// returned wait on the provider at most, amplop's choice: a call not
	// answered by then is given up.
	budgetLength = 7 * time.Second
	// budgetReserve is how much of the request's own deadline stays for
	// what follows the provider's calls, amplop's choice: the list of
	// mailboxes after a label change, the writes, and the answer. With a
	// request's 10 seconds, budgetLength fits whole when the request
	// started on time.
	budgetReserve = 3 * time.Second
)

// errBudgetSpent is why a context [WithBudget] returned ended by its own
// budget, rather than with its caller's context. It wraps
// [context.DeadlineExceeded], as net/http fails a request, and the read
// of its answer, with the context's cause rather than its Err.
var errBudgetSpent = fmt.Errorf("provider budget spent: %w", context.DeadlineExceeded)

// WithBudget returns ctx ending after the provider budget (budgetLength),
// or earlier to keep a reserve (budgetReserve) of ctx's own deadline for
// what follows the provider's calls, and the function that releases it.
func WithBudget(ctx context.Context) (context.Context, context.CancelFunc) {
	// WithDeadline and WithTimeout keep the parent's end when it comes
	// first (https://pkg.go.dev/context#WithDeadline), so the earlier of
	// the two ends wins without amplop reading a clock.
	stopReserve := context.CancelFunc(func() {})
	if deadline, ok := ctx.Deadline(); ok {
		ctx, stopReserve = context.WithDeadlineCause(ctx, deadline.Add(-budgetReserve), errBudgetSpent)
	}
	budget, stopBudget := context.WithTimeoutCause(ctx, budgetLength, errBudgetSpent)
	return budget, func() {
		stopBudget()
		stopReserve()
	}
}

// BusyIfSpent returns err, from a call made with budget, a context
// [WithBudget] returned, as wrapping [ErrBusy] when the budget running
// out caused it. It returns err as it is otherwise, e.g. when the
// caller's own context ended first, or when err wraps
// [ErrOwnStepOutOfTime]: a step of amplop's own was running then, and has
// said so. A step of amplop's own that [OwnStepOutOfTimeIfSpent] did not
// name first is reported as the provider's.
func BusyIfSpent(budget context.Context, err error) error {
	if spent(budget, err) && !errors.Is(err, ErrOwnStepOutOfTime) {
		return fmt.Errorf("%w: %w", ErrBusy, err)
	}
	return err
}

// ErrOwnStepOutOfTime means a provider budget ran out while a step of
// amplop's own was running, e.g. a write that waits for a lock. Trying
// later may succeed.
var ErrOwnStepOutOfTime = errors.New("provider budget ran out in a step of amplop's own")

// OwnStepOutOfTimeIfSpent returns err, from a step of amplop's own made
// with ctx, as wrapping [ErrOwnStepOutOfTime] when a budget [WithBudget]
// set on ctx ran out and caused it. It returns err as it is otherwise,
// e.g. with a job's context, which has no budget.
//
// DESIGN: it names the step that was running, or that could not start,
// when the budget ran out, not the one that used most of it: a step of
// amplop's own cut off right after a provider call that answered just in
// time is named. Only the step knows whose it is, and no clock is read.
func OwnStepOutOfTimeIfSpent(ctx context.Context, err error) error {
	if spent(ctx, err) {
		return fmt.Errorf("%w: %w", ErrOwnStepOutOfTime, err)
	}
	return err
}

// spent reports whether the budget of ctx running out caused err.
func spent(ctx context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) && context.Cause(ctx) == errBudgetSpent
}
