package mailapi

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/danielgtaylor/huma/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search"
	"amplop/internal/util/memberid"
	"amplop/internal/util/microtime"
)

// A search that panics is returned as an error, is logged, and gives its
// slot back, leaving nothing counted for its member.
func TestRunningSearchesPanic(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given a member who may run one search.
		var logs bytes.Buffer
		running := newRunningSearches(1, time.Minute, slog.New(slog.NewTextHandler(&logs, nil)))
		member := memberid.From(7)

		// When their search panics.
		_, err := running.run(t.Context(), member, func(context.Context) (search.Page, error) { panic("boom") })

		// Then it is an error and in the log, and their next search runs.
		require.ErrorIs(t, err, errSearchPanicked)
		assert.Contains(t, logs.String(), "search panicked")
		assert.Empty(t, running.members)
		page, err := running.run(t.Context(), member, func(context.Context) (search.Page, error) { return search.Page{Total: 3}, nil })
		require.NoError(t, err)
		assert.Equal(t, 3, page.Total)
	})
}

// A search ends at the timeout, however long its caller waits.
func TestRunningSearchesTimeout(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// Given searches that may run for 20 seconds.
		running := newRunningSearches(1, 20*time.Second, discard)
		start := microtime.Now()

		// When one runs until its context ends.
		_, err := running.run(t.Context(), memberid.From(7), func(ctx context.Context) (search.Page, error) {
			<-ctx.Done()
			return search.Page{}, ctx.Err()
		})

		// Then it ended at the timeout.
		require.ErrorIs(t, err, context.DeadlineExceeded)
		assert.Equal(t, 20*time.Second, microtime.Now().Sub(start))
	})
}

// The page and total limits in the contract are the most matches a search
// counts.
func TestSearchConversationsBounds(t *testing.T) {
	doc := document(t, newAPI(discard, memberCheck, Services{}))
	operation := doc.Paths["/conversations/search"].Get
	var page *huma.Param
	for _, p := range operation.Parameters {
		if p.Name == "page" {
			page = p
		}
	}
	total := doc.Components.Schemas.Map()["ConversationSearchPage"].Properties["total"]

	require.NotNil(t, page)
	assert.InDelta(t, float64(search.MaxTotal), *page.Schema.Maximum, 0)
	assert.InDelta(t, float64(search.MaxTotal), *total.Maximum, 0)
}

// A search gives its slot back before it answers, so the client's next search
// finds the slot free.
func TestRunningSearchesFreeFirst(t *testing.T) {
	running := newRunningSearches(1, time.Minute, discard)
	find := func(context.Context) (search.Page, error) { return search.Page{}, nil }

	// Given other members whose searches keep the slots' lock busy. Without
	// them giving a slot back takes no time, and the wrong order would pass.
	stop := make(chan struct{})
	var others sync.WaitGroup
	for n := range 4 {
		others.Go(func() {
			for {
				select {
				case <-stop:
					return
				default:
					_, _ = running.run(context.Background(), memberid.From(int64(100+n)), find)
				}
			}
		})
	}
	defer others.Wait()
	defer close(stop)

	// When a member who may run one search sends them one after another, then
	// none is refused.
	for n := range 10_000 {
		_, err := running.run(t.Context(), memberid.From(7), find)
		require.NoError(t, err, "search %d", n)
	}
}

// Byte offsets become UTF-16 code units: one for a character up to U+FFFF,
// two past it.
func TestTextMatchesOf(t *testing.T) {
	text := "a é ✓ 😀 z"
	spans := []search.Span{
		{Start: strings.Index(text, "é"), Length: len("é")},
		{Start: strings.Index(text, "✓"), Length: len("✓")},
		{Start: strings.Index(text, "😀"), Length: len("😀")},
		{Start: strings.Index(text, "z"), Length: 1},
	}

	got := textMatchesOf(text, spans)

	assert.Equal(t, []textMatch{{Start: 2, Length: 1}, {Start: 4, Length: 1}, {Start: 6, Length: 2}, {Start: 9, Length: 1}}, got)
}
