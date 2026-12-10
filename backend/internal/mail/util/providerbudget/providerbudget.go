// Package providerbudget bounds how long a member's request waits on
// their mail provider.
package providerbudget

import (
	"context"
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

// Within returns ctx ending after [Budget], or earlier to keep [Reserve]
// of ctx's own deadline, and the function that releases it.
func Within(ctx context.Context) (context.Context, context.CancelFunc) {
	// WithDeadline and WithTimeout keep the parent's end when it comes
	// first (https://pkg.go.dev/context#WithDeadline), so the earlier of
	// the two ends wins without amplop reading a clock.
	stopReserve := context.CancelFunc(func() {})
	if deadline, ok := ctx.Deadline(); ok {
		ctx, stopReserve = context.WithDeadline(ctx, deadline.Add(-Reserve))
	}
	budget, stopBudget := context.WithTimeout(ctx, Budget)
	return budget, func() {
		stopBudget()
		stopReserve()
	}
}
