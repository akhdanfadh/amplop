package meilisearch

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search"
	"amplop/internal/mail/search/searchtest"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
	"amplop/internal/util/sensitive"
)

// A member, and an account of theirs.
var owner = memberid.From(1)

const account int64 = 11

func TestContract(t *testing.T) {
	searchtest.RunContract(t, func(t *testing.T) search.Index { return newIndex(t) })
}

// A call past its deadline returns the deadline's error, so the API can
// answer 503 rather than 500.
func TestDeadline(t *testing.T) {
	index := newIndex(t)
	ctx, cancel := context.WithDeadline(t.Context(), microtime.Now().Add(-time.Second))
	defer cancel()

	_, searchErr := index.Search(ctx, owner, search.Query{Text: "invoice", Page: 1, PageSize: 10})
	upsertErr := index.Upsert(ctx, []search.Document{message("Invoice")})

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
