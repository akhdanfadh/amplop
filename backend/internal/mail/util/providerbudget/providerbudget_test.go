package providerbudget

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/util/microtime"
)

// A provider call may wait the budget, or less to keep the reserve of the
// caller's own deadline. Time in a synctest bubble moves only when every
// goroutine waits (https://pkg.go.dev/testing/synctest), so the wait read
// is exact and no real time passes.
func TestWithin(t *testing.T) {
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

				budget, cancel := Within(ctx)
				defer cancel()
				<-budget.Done()

				assert.Equal(t, c.want, microtime.Now().Sub(start))
				assert.ErrorIs(t, budget.Err(), context.DeadlineExceeded)
			})
		})
	}
}
