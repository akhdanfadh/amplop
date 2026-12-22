package server

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/hashicorp/go-gatedio"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/search/meilisearch"
	"amplop/internal/util/sensitive"
)

// searchStandIn returns the address of a Meilisearch stand-in holding one
// member's index, and the count of settings updates it received. It
// answers 500 to the first list of indexes when failFirst is set, and
// reports the settings task as taskStatus.
func searchStandIn(t *testing.T, failFirst bool, taskStatus string) (string, *atomic.Int64) {
	t.Helper()
	var lists, updates atomic.Int64
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/indexes":
			if lists.Add(1) == 1 && failFirst {
				w.WriteHeader(http.StatusInternalServerError)
				_, _ = w.Write([]byte(`{"message":"down","code":"internal","type":"internal","link":""}`))
				return
			}
			_, _ = w.Write([]byte(`{"results":[{"uid":"messages_1"}],"offset":0,"limit":20,"total":1}`))
		case r.Method == http.MethodPatch && r.URL.Path == "/indexes/messages_1/settings":
			updates.Add(1)
			w.WriteHeader(http.StatusAccepted)
			_, _ = w.Write([]byte(`{"taskUid":7,"indexUid":"messages_1","status":"enqueued","type":"settingsUpdate","enqueuedAt":"2026-01-01T00:00:00Z"}`))
		case r.Method == http.MethodGet && r.URL.Path == "/tasks/7":
			_, _ = w.Write([]byte(`{"uid":7,"indexUid":"messages_1","status":"` + taskStatus + `","type":"settingsUpdate"}`))
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return server.URL, &updates
}

// inOrder reports whether got holds each of lines, in their order.
func inOrder(got string, lines []string) bool {
	for _, line := range lines {
		at := strings.Index(got, line)
		if at < 0 {
			return false
		}
		got = got[at+len(line):]
	}
	return true
}

// A failed attempt to apply the search index's settings is logged as an
// error and tried again after jobs.SearchRetry, until one succeeds, and
// none after it. An attempt whose task outlasts jobs.SearchAttempt is
// logged as a warning and tried again.
func TestApplySearchSettings(t *testing.T) {
	const notApplied = `msg="search settings not applied; trying again later"`
	cases := map[string]struct {
		failFirst   bool
		taskStatus  string
		want        []string
		wantUpdates int64 // 0: not counted, as a task that never ends is sent again on every attempt
	}{
		"fails, then succeeds": {true, "succeeded", []string{"level=ERROR " + notApplied, `level=INFO msg="search settings applied"`}, 1},
		"task outlasts":        {false, "processing", []string{"level=WARN " + notApplied, "level=WARN " + notApplied}, 0},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			// Given a stand-in for Meilisearch and short waits.
			address, updates := searchStandIn(t, c.failFirst, c.taskStatus)
			index := meilisearch.New(meilisearch.Settings{URL: address, Key: sensitive.NewText("a-test-master-key"), IndexPrefix: "messages_"})
			jobs := DefaultJobs()
			jobs.SearchAttempt = 200 * time.Millisecond
			jobs.SearchRetry = 10 * time.Millisecond
			logs := gatedio.NewByteBuffer()
			logger := slog.New(slog.NewTextHandler(logs, nil))

			// When the copy applies the settings.
			stop := applySearchSettings(context.Background(), index, jobs, logger)
			t.Cleanup(stop)

			// Then its log holds each line, in order. The limit only
			// reports a loop that stopped trying.
			require.Eventually(t, func() bool { return inOrder(logs.String(), c.want) }, 10*time.Second, 10*time.Millisecond)
			if c.wantUpdates == 0 {
				return
			}

			// And once the loop has ended, it sent the settings only for
			// the attempt that succeeded.
			stop()
			assert.Equal(t, c.wantUpdates, updates.Load(), "settings updates sent; log:\n%s", logs.String())
		})
	}
}
