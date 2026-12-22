package provider

import "context"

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
