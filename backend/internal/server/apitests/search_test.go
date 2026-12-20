package apitests

import (
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/dbos-inc/dbos-transact-golang/dbos"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
)

// searchRebuild is the schedule that indexes every member's mail again.
const searchRebuild = "amplop.search-rebuild.nightly"

// found returns the subjects of member's conversations that a search
// through api finds for query, e.g. "q=invoice".
func found(t testing.TB, api *servertest.Copy, member *http.Client, query string) []string {
	t.Helper()
	var page struct {
		Data struct {
			Results []struct{ Match struct{ Subject string } }
		}
	}
	getJSON(t, member, api.URL.JoinPath("/api/v0/conversations/search").String()+"?place=all&"+query, http.StatusOK, &page)
	subjects := []string{}
	for _, result := range page.Data.Results {
		subjects = append(subjects, result.Match.Subject)
	}
	return subjects
}

// The background fetch's bodies reach search. The subtests run in order on
// one deployment, and none opens a message, which would fetch its content
// again; the last deletes some.
func TestSearchBodies(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	// Past the 1 MiB of text search reads of a message, in tags alone, so
	// its own words come first.
	tags := strings.Repeat("<b></b>", (1<<20)/len("<b></b>")+1)
	// A snippet of its own, so no word of a body reaches the index by it.
	const snippet = "x"
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Both", Snippet: snippet, Body: "plumword hidden pearword", HTML: "<p>cherryword shown pearword</p>"},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "File", Snippet: snippet, Raw: mimeMessage("File", "mixed",
				mimePart("See the file", "Content-Type: text/plain; charset=utf-8"),
				mimePart("JVBERi0xLjQK", "Content-Type: application/pdf; name=\"a.pdf\"", "Content-Disposition: attachment; filename=\"a.pdf\"", "Content-Transfer-Encoding: base64"))},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "Limit", Snippet: snippet, Body: "quinceword", HTML: "<p>damsonword</p>" + tags},
			{ID: "m4", Mailbox: alex, From: "blair@example.com", Subject: "Long", Snippet: snippet, Raw: longLatin1()},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	require.Empty(t, found(t, api, member, "q=cherryword"), "found before its body was fetched")
	fire(t, deployment, messageBodiesSchedule)
	deployment.WaitForJobs(t)

	for _, c := range []struct {
		name, query string
		want        []string
	}{
		{"a word the view shows", "q=cherryword", []string{"Both"}},
		{"a word of the alternative it hides", "q=plumword", []string{"Both"}},
		{"a file", "has=attachment", []string{"File"}},
		{"a word of a body past the limit", "q=damsonword", []string{"Limit"}},
		{"a word the limit left no room for", "q=quinceword", []string{}},
		{"a word of a body sent apart", "q=" + url.QueryEscape(longLatin1Words), []string{"Long"}},
	} {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, found(t, api, member, c.query))
		})
	}

	// The preview is cut from what the view shows, not its alternative.
	t.Run("a word of both", func(t *testing.T) {
		var page struct {
			Data struct {
				Results []struct{ Match struct{ Preview string } }
			}
		}
		getJSON(t, member, api.URL.JoinPath("/api/v0/conversations/search").String()+"?place=all&q=pearword", http.StatusOK, &page)
		require.Len(t, page.Data.Results, 1)
		assert.Equal(t, "cherryword shown pearword", page.Data.Results[0].Match.Preview)
	})

	// A body the store lost leaves the message found by the rest of its
	// words.
	t.Run("a lost body", func(t *testing.T) {
		// 1. Delete the HTML while no job runs.
		id := messageIDs(t, deployment, account)["m1"]
		ref := messagecontent.Ref{Account: account, ID: blobOf(t, deployment, id, "text", "text/html")}
		require.NoError(t, contentStore(api).Delete(t.Context(), []messagecontent.Ref{ref}))

		// 2. Index the mail again: the lost word going proves that the
		// index read the content after 1.
		fire(t, deployment, searchRebuild)
		deployment.WaitForJobs(t)

		assert.Empty(t, found(t, api, member, "q=cherryword"))
		assert.Equal(t, []string{"Both"}, found(t, api, member, "q=plumword"))
	})
}

// A store that fails while search reads a body fails the rebuild, which
// keeps the words indexed before, rather than indexing the message without
// them.
func TestSearchStoreDown(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users:    []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Both", Snippet: "x", Body: "plumword"}},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.API})
	// The worker reaches the store through a proxy the test can stop: a
	// worker whose store is down from its start does not start.
	var down atomic.Bool
	forward := httputil.NewSingleHostReverseProxy(api.Config.S3.Endpoint)
	store := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusForbidden)
			return
		}
		forward.ServeHTTP(w, r)
	}))
	t.Cleanup(store.Close)
	deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker, Settings: map[string]string{"AMPLOP_S3_ENDPOINT": store.URL}})
	member := deployment.Member(t)
	connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	fire(t, deployment, messageBodiesSchedule)
	deployment.WaitForJobs(t)
	require.Equal(t, []string{"Both"}, found(t, api, member, "q=plumword"))

	down.Store(true)
	_, err := dbos.TriggerSchedule[any](deployment.Jobs(t), searchRebuild)
	require.NoError(t, err)
	deployment.WaitForJobs(t, "amplop.search-member-rebuild", "amplop.search-rebuild-schedule")
	assert.Contains(t, deployment.Logs(), `msg="search member rebuild failed"`)

	assert.Equal(t, []string{"Both"}, found(t, api, member, "q=plumword"))
}
