// Package providerbudget bounds how long a member's request waits on
// their mail provider, and lets a change it started there finish.
package providerbudget

import (
	"context"
	"errors"
	"fmt"
	"time"
)

const (
	// Budget is how long a request waits on its provider at most,
	// amplop's choice: a call not answered by then is given up.
	Budget = 7 * time.Second
	// Reserve is how much of the request's own deadline stays for what
	// follows the provider's calls, amplop's choice: the list of mailboxes
	// after a label change, the writes, and the answer. With a request's
	// 10 seconds, Budget fits whole when the request started on time.
	Reserve = 3 * time.Second
)

// errSpent is why a context [Within] returned ended by its own budget,
// rather than with its caller's context. It wraps
// [context.DeadlineExceeded], as net/http fails a request, and the read
// of its answer, with the context's cause rather than its Err.
var errSpent = fmt.Errorf("provider budget spent: %w", context.DeadlineExceeded)

// Within returns ctx ending after [Budget], or earlier to keep [Reserve]
// of ctx's own deadline, and the function that releases it.
func Within(ctx context.Context) (context.Context, context.CancelFunc) {
	// WithDeadline and WithTimeout keep the parent's end when it comes
	// first (https://pkg.go.dev/context#WithDeadline), so the earlier of
	// the two ends wins without amplop reading a clock.
	stopReserve := context.CancelFunc(func() {})
	if deadline, ok := ctx.Deadline(); ok {
		ctx, stopReserve = context.WithDeadlineCause(ctx, deadline.Add(-Reserve), errSpent)
	}
	budget, stopBudget := context.WithTimeoutCause(ctx, Budget, errSpent)
	return budget, func() {
		stopBudget()
		stopReserve()
	}
}

// Detached returns ctx without its cancellation, its deadline kept, and
// the function that releases it. A request works with it from where it
// starts to change something at the provider: what changed there must then
// be saved, and a client that leaves, which cancels its request's context,
// takes nothing back. The request's own time still bounds the work.
func Detached(ctx context.Context) (context.Context, context.CancelFunc) {
	detached := context.WithoutCancel(ctx)
	if deadline, ok := ctx.Deadline(); ok {
		return context.WithDeadline(detached, deadline)
	}
	return detached, func() {}
}

// Exceeded reports whether err, from a call made with budget, a context
// [Within] returned, came from the budget running out: the provider took
// too long. It is false when the caller's own context ended first.
func Exceeded(budget context.Context, err error) bool {
	return errors.Is(err, context.DeadlineExceeded) && context.Cause(budget) == errSpent
}
