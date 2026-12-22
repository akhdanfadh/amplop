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
// caller's own context ended first.
//
// It does not ask which step was running: a step of amplop's own made
// with budget, e.g. the write that records a refused refresh token, is
// reported as the provider's too (#40 tracks naming who was slow).
func BusyIfSpent(budget context.Context, err error) error {
	if errors.Is(err, context.DeadlineExceeded) && context.Cause(budget) == errBudgetSpent {
		return fmt.Errorf("%w: %w", ErrBusy, err)
	}
	return err
}
