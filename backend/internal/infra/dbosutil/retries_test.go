package dbosutil

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/util/microtime"
)

// retriesUnderTest waits 1, 2, then 2 minutes.
var retriesUnderTest = Retries{Attempts: 3, Base: time.Minute, Ceiling: 2 * time.Minute}

// A try that fails is made again after each wait, until one succeeds or the
// tries are used up, and each failed try that another follows is logged.
func TestRetryWaits(t *testing.T) {
	// errTry is what try n fails with, its own so a mix-up shows.
	errTry := func(n int64) error { return fmt.Errorf("try %d not sent", n) }
	// warning is the line for failed try n, followed by a wait of retryIn.
	warning := func(n int64, retryIn time.Duration) loggedRecord {
		return loggedRecord{slog.LevelWarn, "not sent; trying again later", map[string]any{
			"try": n, "tries": int64(4), "retry_in": retryIn, "err": errTry(n),
		}}
	}
	for _, c := range []struct {
		name     string
		failures int // how many tries fail before one succeeds
		at       []time.Duration
		value    string
		err      error
		logged   []loggedRecord
	}{
		{
			name: "every try fails", failures: 4,
			at:     []time.Duration{0, time.Minute, 3 * time.Minute, 5 * time.Minute},
			err:    errTry(4),
			logged: []loggedRecord{warning(1, time.Minute), warning(2, 2*time.Minute), warning(3, 2*time.Minute)},
		},
		{
			name: "succeeds after two failures", failures: 2,
			at:     []time.Duration{0, time.Minute, 3 * time.Minute},
			value:  "sent",
			logged: []loggedRecord{warning(1, time.Minute), warning(2, 2*time.Minute)},
		},
	} {
		t.Run(c.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				// Given a call that fails as often as the row says.
				started := microtime.Now()
				var at []time.Duration
				try := func(context.Context) (string, error) {
					at = append(at, time.Since(started))
					if len(at) <= c.failures {
						return "", errTry(int64(len(at)))
					}
					return "sent", nil
				}
				logged := &recordingHandler{}

				// When it is retried.
				value, err := Retry(t.Context(), retriesUnderTest, slog.New(logged), "not sent; trying again later", try)

				// Then the tries come at the policy's times, each failed one
				// that another follows has its line, and the last one's value
				// or error is returned.
				assert.Equal(t, c.err, err)
				assert.Equal(t, c.value, value)
				assert.Equal(t, c.at, at)
				assert.Equal(t, c.logged, logged.records)
			})
		})
	}
}

// A context that ends while Retry waits, or during a try whose call then
// fails, ends the call at once, with the context's error and no further try.
// One that ends during a try that succeeds takes nothing away: its value is
// returned.
func TestRetryStopped(t *testing.T) {
	t.Run("during a wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			// Given a call that fails, and a context that ends half a minute
			// into the wait after it.
			started := microtime.Now()
			tries := 0
			try := func(context.Context) (string, error) {
				tries++
				time.AfterFunc(30*time.Second, cancel)
				return "", errors.New("not sent")
			}

			// When it is retried.
			_, err := Retry(ctx, retriesUnderTest, discard, "not sent; trying again later", try)

			// Then the wait ends there, after one try.
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 1, tries)
			assert.Equal(t, 30*time.Second, time.Since(started))
		})
	})

	t.Run("during a try", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()

			// Given a call that fails because its context ended.
			started := microtime.Now()
			tries := 0
			try := func(context.Context) (string, error) {
				tries++
				cancel()
				return "", errors.New("not sent")
			}
			logged := &recordingHandler{}

			// When it is retried.
			_, err := Retry(ctx, retriesUnderTest, slog.New(logged), "not sent; trying again later", try)

			// Then no wait starts, after one try.
			require.ErrorIs(t, err, context.Canceled)
			assert.Equal(t, 1, tries)
			assert.Zero(t, time.Since(started))
			// A line would announce a wait that does not happen.
			assert.Empty(t, logged.records)
		})
	})

	t.Run("during a try that succeeds", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()

		// Given a call that succeeds as its context ends.
		try := func(context.Context) (string, error) {
			cancel()
			return "sent", nil
		}

		// When it is retried.
		value, err := Retry(ctx, retriesUnderTest, discard, "not sent; trying again later", try)

		// Then its value is kept.
		require.NoError(t, err)
		assert.Equal(t, "sent", value)
	})
}

// loggedRecord is what a test reads of one log record.
type loggedRecord struct {
	level slog.Level
	msg   string
	attrs map[string]any
}

// recordingHandler keeps every record it is given. One goroutine logs to it.
type recordingHandler struct{ records []loggedRecord }

func (h *recordingHandler) Enabled(context.Context, slog.Level) bool { return true }

func (h *recordingHandler) Handle(_ context.Context, record slog.Record) error {
	attrs := map[string]any{}
	record.Attrs(func(attr slog.Attr) bool {
		attrs[attr.Key] = attr.Value.Any()
		return true
	})
	h.records = append(h.records, loggedRecord{record.Level, record.Message, attrs})
	return nil
}

// WithAttrs and WithGroup are not called: Retry adds nothing to its logger.
func (h *recordingHandler) WithAttrs([]slog.Attr) slog.Handler { return h }

func (h *recordingHandler) WithGroup(string) slog.Handler { return h }
