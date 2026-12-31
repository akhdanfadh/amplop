package meilisearch

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// A member, and an account of theirs.
var owner = memberid.From(1)

const account int64 = 11

// A call past its deadline returns the deadline's error, so the API can
// answer 503 rather than 500.
func TestDeadline(t *testing.T) {
	index := newIndex(t)
	ctx, cancel := context.WithDeadline(t.Context(), microtime.Now().Add(-time.Second))
	defer cancel()

	_, searchErr := index.Search(ctx, owner, search.Query{Text: "invoice", Page: 1, PageSize: 10})
	upsertErr := index.Upsert(ctx, owner, documentsOf(message("Invoice")))

	require.ErrorIs(t, searchErr, context.DeadlineExceeded)
	require.ErrorIs(t, upsertErr, context.DeadlineExceeded)
}

// A refused request names Meilisearch's code, not its message.
func TestRefusedKey(t *testing.T) {
	index := New(Settings{URL: address, Key: sensitive.NewText("not-the-master-key"), IndexPrefix: newPrefix()})

	_, err := index.Search(t.Context(), owner, search.Query{Text: "invoice", Page: 1, PageSize: 10})

	require.EqualError(t, err, "search: Meilisearch answered HTTP 403 invalid_api_key")
}

// The client sends a request again while Meilisearch answers 503, one of
// the statuses its README says it retries, up to [maxRetries] times, and
// stops waiting when the call's context ends.
func TestRetries(t *testing.T) {
	q := search.Query{Text: "invoice", Page: 1, PageSize: 10}

	t.Run("answered on the last retry", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			statuses := append(slices.Repeat([]int{http.StatusServiceUnavailable}, maxRetries), http.StatusOK)
			answers := &script{statuses: statuses}

			_, err := scripted(answers).Search(t.Context(), owner, q)

			require.NoError(t, err)
			require.Len(t, answers.bodies, maxRetries+1)
			assert.NotEmpty(t, answers.bodies[0])
			for _, body := range answers.bodies[1:] {
				assert.Equal(t, answers.bodies[0], body)
			}
		})
	})

	t.Run("used up", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			answers := &script{statuses: []int{http.StatusServiceUnavailable}}

			_, err := scripted(answers).Search(t.Context(), owner, q)

			require.ErrorIs(t, err, search.ErrUnavailable)
			assert.Len(t, answers.bodies, maxRetries+1)
		})
	})

	t.Run("context ends in a wait", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			answers := &script{statuses: []int{http.StatusServiceUnavailable}}
			ctx, cancel := context.WithTimeout(t.Context(), time.Millisecond)
			defer cancel()
			start := microtime.Now()

			_, err := scripted(answers).Search(ctx, owner, q)
			elapsed := microtime.Now().Sub(start)

			require.ErrorIs(t, err, context.DeadlineExceeded)
			assert.Len(t, answers.bodies, 1)
			// The fake clock moves only while every goroutine of the test
			// waits, so the call returns at the deadline, not at the end of
			// the client's wait.
			assert.Equal(t, time.Millisecond, elapsed)
		})
	})
}

// An answer whose body fails while read keeps the read's error, which is
// not the client's own error type.
func TestUnreadableAnswer(t *testing.T) {
	errBroken := errors.New("connection reset")
	answers := &script{statuses: []int{http.StatusOK}, broken: errBroken}

	_, err := scripted(answers).Search(t.Context(), owner, search.Query{Text: "invoice", Page: 1, PageSize: 10})

	require.ErrorIs(t, err, errBroken)
}

// Searches side by side keep their connections for the next ones, more than
// the two Go keeps for one server by default ([http.DefaultMaxIdleConnsPerHost]).
func TestConnectionsKept(t *testing.T) {
	// Given a server that answers no search before the test lets it.
	const searches = http.DefaultMaxIdleConnsPerHost + 1
	arrived, answer := make(chan struct{}), make(chan struct{})
	var opened atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived <- struct{}{}
		<-answer
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"hits":[],"totalHits":0}`)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	index := New(Settings{URL: server.URL, Key: masterKey, IndexPrefix: newPrefix()})

	// When searches run side by side, twice.
	for range 2 {
		errs := make(chan error, searches)
		for range searches {
			go func() {
				_, err := index.Search(t.Context(), owner, search.Query{Text: "invoice", Page: 1, PageSize: 10})
				errs <- err
			}()
		}
		for range searches {
			<-arrived
		}
		for range searches {
			answer <- struct{}{}
		}
		for range searches {
			require.NoError(t, <-errs)
		}
	}

	// Then the second round opened no connection.
	assert.Equal(t, int64(searches), opened.Load())
}

// Close closes a connection no call uses, and leaves a running call to its end.
func TestClose(t *testing.T) {
	// Given a server that answers no search before the test lets it, and that
	// counts its open connections.
	arrived, answer := make(chan struct{}), make(chan struct{})
	var open atomic.Int64
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		arrived <- struct{}{}
		<-answer
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"hits":[],"totalHits":0}`)
	}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		switch state {
		case http.StateNew:
			open.Add(1)
		case http.StateClosed:
			open.Add(-1)
		}
	}
	server.Start()
	t.Cleanup(server.Close)
	index := New(Settings{URL: server.URL, Key: masterKey, IndexPrefix: newPrefix()})
	errs := make(chan error, 2)
	for range 2 {
		go func() {
			_, err := index.Search(t.Context(), owner, search.Query{Text: "invoice", Page: 1, PageSize: 10})
			errs <- err
		}()
	}
	<-arrived
	<-arrived
	// One of the two searches ends, and its connection is kept.
	answer <- struct{}{}
	require.NoError(t, <-errs)
	require.Equal(t, int64(2), open.Load())

	// When
	index.Close()

	// Then only the running search's connection is left, and it is answered.
	// The limit only reports a connection that stayed.
	assert.Eventually(t, func() bool { return open.Load() == 1 }, 10*time.Second, time.Millisecond, "the kept connection stayed open")
	answer <- struct{}{}
	require.NoError(t, <-errs)
}

// silent takes every request and never answers it.
type silent struct{}

// RoundTrip waits until r is given up.
func (silent) RoundTrip(r *http.Request) (*http.Response, error) {
	<-r.Context().Done()
	return nil, r.Context().Err()
}

// A request that gets no answer fails after [requestTimeout] as a Meilisearch
// that is unavailable.
func TestLostAnswer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a Meilisearch that never answers.
		index := scripted(silent{})
		start := microtime.Now()

		// When a member's document is written with no deadline.
		err := index.Upsert(t.Context(), owner, documentsOf(message("Invoice")))

		// Then the write ends by itself.
		require.ErrorIs(t, err, search.ErrUnavailable)
		assert.Equal(t, requestTimeout, microtime.Now().Sub(start))
	})
}

// stalled takes every write, answers every request, and applies nothing.
type stalled struct{}

// RoundTrip answers r with a task of the index messages_1 that waits its turn.
func (stalled) RoundTrip(r *http.Request) (*http.Response, error) {
	status := http.StatusOK
	if r.Method != http.MethodGet {
		status = http.StatusAccepted
	}
	body := io.NopCloser(strings.NewReader(`{"taskUid":7,"uid":7,"indexUid":"messages_1","status":"enqueued"}`))
	header := http.Header{"Content-Type": {"application/json"}}
	return &http.Response{StatusCode: status, Header: header, Body: body, Request: r}, nil
}

// A write Meilisearch takes and never applies fails after [taskTimeout] as a
// Meilisearch that is unavailable, not as the caller's own deadline. The error
// names the index, in the words docker/README.md tells an operator to look for.
func TestStalledWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a Meilisearch that applies no write.
		index := scripted(stalled{})
		start := microtime.Now()

		// When a member's document is written with no deadline.
		err := index.Upsert(t.Context(), owner, documentsOf(message("Invoice")))

		// Then the write ends by itself.
		require.ErrorIs(t, err, search.ErrUnavailable)
		require.NotErrorIs(t, err, context.DeadlineExceeded)
		require.ErrorContains(t, err, "Meilisearch did not apply task 7 of index messages_1 ")
		assert.Equal(t, taskTimeout, microtime.Now().Sub(start))
	})
}

// A caller whose own deadline ends the wait for a write first gets that
// deadline's error, not [taskTimeout]'s.
func TestStalledWriteDeadline(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a Meilisearch that applies no write, and a caller with less
		// time than a write may take.
		index := scripted(stalled{})
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()

		// When a member's document is written.
		err := index.Upsert(ctx, owner, documentsOf(message("Invoice")))

		// Then the error is the caller's deadline.
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.NotErrorIs(t, err, search.ErrUnavailable)
	})
}
