package session

import (
	"context"
	"log/slog"
	"sync"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"

	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// Fewer clients than the warning asks for never have as many attempts as a
// count reads, so what it leaves unread hides no warning.
func TestGuessesRead(t *testing.T) {
	assert.Greater(t, guessesRead, (manyClients-1)*pairLimit.Max)
}

// Of many wrong passwords for one account at once, one gives the warning.
// Without the memory's lock two could, or end the process by writing one map
// together, which the race detector reports.
func TestGuessWarningsAtOnce(t *testing.T) {
	// Given an account the log has not warned about.
	warnings := guessWarnings{warned: map[memberid.ID]time.Time{}}
	now := microtime.Now()
	start := make(chan struct{})
	var due atomic.Int64
	var asking sync.WaitGroup
	for range 100 {
		asking.Go(func() {
			<-start
			if warnings.due(memberid.From(7), now) {
				due.Add(1)
			}
		})
	}

	// When 100 requests ask at once whether a warning is due.
	close(start)
	asking.Wait()

	// Then it is for one of them.
	assert.Equal(t, int64(1), due.Load())
}

// stuckStorage plays a database that never answers a count.
type stuckStorage struct{ Storage }

func (stuckStorage) ReadGuessing(ctx context.Context, _ string, _ time.Time, _ int32) (Guessing, error) {
	<-ctx.Done()
	return Guessing{}, ctx.Err()
}

// A database that never answers holds a wrong password's answer for
// [guessingTimeout] and no longer.
func TestWarnGuessingStuck(t *testing.T) {
	// The clock of a synctest bubble is fake, so nothing waits.
	synctest.Test(t, func(t *testing.T) {
		// Given a database that never answers, and a request with more time.
		service := New(stuckStorage{}, nil, nil, microtime.Now, slog.New(slog.DiscardHandler))
		request, end := context.WithTimeout(t.Context(), 2*guessingTimeout)
		defer end()
		began := microtime.Now()

		// When its guess is counted.
		service.warnGuessing(request, "member@example.com")

		// Then the count is given up at the bound.
		assert.Equal(t, guessingTimeout, microtime.Now().Sub(began))
	})
}
