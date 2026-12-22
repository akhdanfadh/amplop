package provider

import (
	"context"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/util/microtime"
)

// Detached work outlives its caller's cancellation, and ends with the
// caller's deadline when there is one.
func TestDetached(t *testing.T) {
	t.Run("a deadline", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			start := microtime.Now()
			ctx, leave := context.WithTimeout(t.Context(), 10*time.Second)

			detached, stop := Detached(ctx)
			defer stop()
			leave()
			<-detached.Done()

			assert.Equal(t, 10*time.Second, microtime.Now().Sub(start))
			assert.ErrorIs(t, detached.Err(), context.DeadlineExceeded)
		})
	})
	t.Run("no deadline", func(t *testing.T) {
		ctx, leave := context.WithCancel(t.Context())

		detached, stop := Detached(ctx)
		defer stop()
		leave()

		assert.NoError(t, detached.Err())
	})
}
