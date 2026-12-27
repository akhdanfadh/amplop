package apitests

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
	"uuid"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/mail/messagecontent"
	"amplop/internal/mail/messagecontent/folder"
	"amplop/internal/mail/provider/google/googleemulator"
	"amplop/internal/server/servertest"
	"amplop/internal/util/microtime"
)

// contentAnswer is what a test reads of Get Message Content's answer.
type contentAnswer struct {
	Bodies []struct {
		PartID    string `json:"partId"`
		Type      string
		URL       string
		RemoteURL *string `json:"remoteUrl"`
		Text      *string
		Clipped   bool
	}
	Remote      string
	Attachments []contentAttachment
}

type contentAttachment struct {
	PartID    string `json:"partId"`
	Filename  string
	MediaType string `json:"mediaType"`
	Size      int64
	URL       string
}

// messagePath is the path of message id's content, body, or part under
// api's address, e.g. place "content" or "parts/0.1".
func messagePath(id, place string) string {
	return "/api/v0/messages/" + id + "/" + place
}

// readContent opens message id as member through api, requires a 200, and
// returns its content.
func readContent(t testing.TB, api *servertest.Copy, member *http.Client, id string) contentAnswer {
	t.Helper()
	var content struct{ Data contentAnswer }
	getJSON(t, member, api.URL.JoinPath(messagePath(id, "content")).String(), http.StatusOK, &content)
	return content.Data
}

// load gets path, which may carry a query, as member's browser loads it as
// dest, a Sec-Fetch-Dest value, and returns the answer and its body.
func load(t testing.TB, api *servertest.Copy, member *http.Client, path, dest string) (answer, string) {
	t.Helper()
	request, err := http.NewRequest(http.MethodGet, api.URL.String()+path, nil)
	require.NoError(t, err)
	request.Header.Set("Sec-Fetch-Dest", dest)
	resp, err := member.Do(request)
	require.NoError(t, err)
	defer resp.Body.Close()
	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return answer{StatusCode: resp.StatusCode, Header: resp.Header}, string(body)
}

// The folders amplop makes in a content folder (messagecontent/folder's
// package comment): for the files still being written, and for the content
// it synced.
const (
	tmpFolder    = "amplop-content/tmp"
	syncedFolder = "amplop-content/synced"
)

// contentStore returns the store on the folder deployment's copies keep
// content in, dating files by the deployment's clock as they do.
func contentStore(t testing.TB, deployment *servertest.Deployment, api *servertest.Copy) *folder.Store {
	t.Helper()
	store, err := folder.Open(t.Context(), api.Config.ContentFolder, deployment.Clock.Now, slog.New(slog.DiscardHandler))
	require.NoError(t, err)
	return store
}

// startReadOnly starts a copy on a content folder of its own that takes no
// files any more once the copy runs.
func startReadOnly(t *testing.T, deployment *servertest.Deployment) *servertest.Copy {
	t.Helper()
	dir := t.TempDir()
	api := deployment.StartCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_CONTENT_FOLDER": dir}})
	for _, name := range []string{tmpFolder, syncedFolder} {
		require.NoError(t, os.Chmod(filepath.Join(dir, name), 0o500))
		t.Cleanup(func() { assert.NoError(t, os.Chmod(filepath.Join(dir, name), 0o700)) })
	}
	return api
}

// contentFile returns the path of the file that holds ref's content.
func contentFile(t testing.TB, api *servertest.Copy, ref messagecontent.Ref) string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(api.Config.ContentFolder, syncedFolder, strconv.FormatInt(ref.Account, 10), "*", ref.ID.String()))
	require.NoError(t, err)
	require.Len(t, files, 1)
	return files[0]
}

// readFailureWarnings returns how many warnings api logged that content
// blobID of message id can't be read.
func readFailureWarnings(api *servertest.Copy, id string, blobID uuid.UUID) int {
	named := " message_id=" + id + " blob_id=" + blobID.String() + " "
	n := 0
	for line := range strings.Lines(api.Logs()) {
		if strings.Contains(line, `msg="stored message content can't be read"`) && strings.Contains(line, named) {
			n++
		}
	}
	return n
}

// spoilContent are the ways content a row names can be gone.
var spoilContent = map[string]struct {
	spoil func(t testing.TB, file string) // does it to the content's file
	warns bool                            // whether each try to read it logs a warning
}{
	"lost":    {spoil: func(t testing.TB, file string) { require.NoError(t, os.Remove(file)) }},
	"emptied": {warns: true, spoil: func(t testing.TB, file string) { require.NoError(t, os.Truncate(file, 0)) }},
	// The byte is the last of the content's checksum (RFC 1952, section 2.3.1),
	// so a reader has all of the content before it finds the damage.
	"damaged at its end": {warns: true, spoil: func(t testing.TB, file string) {
		content, err := os.ReadFile(file)
		require.NoError(t, err)
		content[len(content)-5] ^= 1
		require.NoError(t, os.WriteFile(file, content, 0o600))
	}},
	// Stands for a disk that fails to read the file.
	"unreadable": {warns: true, spoil: func(t testing.TB, file string) { require.NoError(t, os.Chmod(file, 0)) }},
}

// blobOf returns the ID that message id's only part of kind and mediaType,
// which must be stored, is stored under.
func blobOf(t testing.TB, deployment *servertest.Deployment, id, kind, mediaType string) uuid.UUID {
	t.Helper()
	var blob uuid.UUID
	require.NoError(t, deployment.DB.QueryRow(t.Context(),
		"SELECT blob_id FROM message_parts WHERE message_id = $1 AND kind = $2 AND media_type = $3", id, kind, mediaType).Scan(&blob))
	return blob
}

// partRows returns how many part rows message id has.
func partRows(t testing.TB, deployment *servertest.Deployment, id string) int {
	t.Helper()
	var count int
	require.NoError(t, deployment.DB.QueryRow(t.Context(), "SELECT count(*) FROM message_parts WHERE message_id = $1", id).Scan(&count))
	return count
}

// mimePart returns a part of a raw message: its header fields, a line
// each, and its body.
func mimePart(body string, fields ...string) string {
	return strings.Join(fields, "\r\n") + "\r\n\r\n" + body + "\r\n"
}

// mimeMessage returns a raw message from blair to alex with subject, whose
// parts sit in a multipart of kind, e.g. mixed.
func mimeMessage(subject, kind string, parts ...string) string {
	const boundary = "part"
	message := "From: blair@example.com\r\nTo: alex@example.com\r\nSubject: " + subject + "\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/" + kind + "; boundary=\"" + boundary + "\"\r\n\r\n"
	for _, part := range parts {
		message += "--" + boundary + "\r\n" + part
	}
	return message + "--" + boundary + "--\r\n"
}

// The files of [openedMessage], by the bytes a download gives.
const (
	logoBytes = "\x89PNG logo"
	gifBytes  = "GIF89a spare"
	pdfBytes  = "%PDF-1.4 report"
	pageBytes = "<script>alert(1)</script>"
)

// openedMessage is a message with HTML that has a script, shows one of its
// two inline images and a remote one, and with a PDF and an HTML file.
func openedMessage() string {
	file := func(content string, fields ...string) string {
		return mimePart(base64.StdEncoding.EncodeToString([]byte(content)), append(fields, "Content-Transfer-Encoding: base64")...)
	}
	return mimeMessage("Opened", "mixed",
		mimePart("The plain text", "Content-Type: text/plain; charset=utf-8"),
		mimePart(`<p>Hello</p><script>alert(1)</script><img src="cid:logo"><img src="https://tracker.example/p.gif">`, "Content-Type: text/html; charset=utf-8"),
		file(logoBytes, "Content-Type: image/png; name=\"logo.png\"", "Content-ID: <logo>", "Content-Disposition: inline; filename=\"logo.png\""),
		file(gifBytes, "Content-Type: image/gif; name=\"spare.gif\"", "Content-ID: <spare>", "Content-Disposition: inline; filename=\"spare.gif\""),
		file(pdfBytes, "Content-Type: application/pdf; name=\"report.pdf\"", "Content-Disposition: attachment; filename=\"report.pdf\""),
		file(pageBytes, "Content-Type: text/html; name=\"page.html\"", "Content-Disposition: attachment; filename=\"page.html\""))
}

// A member opens a message before the background fetch reached it: Gmail
// gives its content, which amplop keeps, and the view, the HTML body, and
// each part come from there. The subtests run in order on one deployment,
// on the message opened first unless they name another; the last
// disconnects the account.
func TestMessageContent(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Opened", Raw: openedMessage()},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Never opened", Body: "Hi"},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "File alone", Raw: mimeMessage("File alone", "mixed",
				mimePart("JVBERi0xLjQK", "Content-Type: application/pdf; name=\"a.pdf\"", "Content-Disposition: attachment; filename=\"a.pdf\"", "Content-Transfer-Encoding: base64"))},
			// Its plain text is HTML, which the subtest "two bodies" makes it.
			{ID: "m4", Mailbox: alex, From: "blair@example.com", Subject: "Two bodies", Raw: mimeMessage("Two bodies", "mixed",
				mimePart(`<p>First</p><img src="cid:logo"><img src="https://tracker.example/p.gif">`, "Content-Type: text/plain; charset=utf-8"),
				mimePart(`<p>Second</p><img src="cid:spare">`, "Content-Type: text/html; charset=utf-8"),
				mimePart(base64.StdEncoding.EncodeToString([]byte(gifBytes)), "Content-Type: image/gif; name=\"spare.gif\"", "Content-ID: <spare>", "Content-Disposition: inline; filename=\"spare.gif\"", "Content-Transfer-Encoding: base64"),
				mimePart(base64.StdEncoding.EncodeToString([]byte(logoBytes)), "Content-Type: image/png; name=\"logo.png\"", "Content-ID: <logo>", "Content-Disposition: inline; filename=\"logo.png\"", "Content-Transfer-Encoding: base64"))},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	ids := messageIDs(t, deployment, account)
	id := ids["m1"]
	// asked returns how often amplop asked Gmail for the message.
	asked := func() int { return deployment.Gmail.Requests(http.MethodGet, messagesPath+"/m1") }

	// Opening fetches once and saves; opening again asks Gmail nothing.
	before := asked()
	readContent(t, api, member, id)
	fetched := asked()
	// The emulator rebuilds every message under multipart/mixed, while a
	// mail app puts an image its HTML shows in multipart/related.
	_, err := deployment.DB.Exec(t.Context(), "UPDATE message_parts SET media_type = 'multipart/related' WHERE message_id = $1 AND path = '{}'", id)
	require.NoError(t, err)
	content := readContent(t, api, member, id)
	require.Equal(t, before+1, fetched, "opening it fetches it")
	require.Equal(t, fetched, asked(), "a saved message is read without Gmail")
	require.Len(t, content.Bodies, 1)
	require.Len(t, content.Attachments, 3)
	body := content.Bodies[0]
	partURLs := map[string]string{}
	for _, attachment := range content.Attachments {
		partURLs[attachment.Filename] = attachment.URL
	}

	// The HTML is shown, not its plain alternative, and an inline image the
	// HTML never shows is a download beside the files.
	t.Run("view", func(t *testing.T) {
		assert.Equal(t, "html", body.Type)
		assert.Equal(t, messagePath(id, "bodies/"+body.PartID), body.URL)
		assert.Equal(t, body.URL+"?remote=allowed", *body.RemoteURL)
		assert.Nil(t, body.Text)
		assert.Equal(t, "blocked", content.Remote)
		for i, want := range []contentAttachment{
			{Filename: "report.pdf", MediaType: "application/pdf", Size: int64(len(pdfBytes))},
			{Filename: "page.html", MediaType: "text/html", Size: int64(len(pageBytes))},
			{Filename: "spare.gif", MediaType: "image/gif", Size: int64(len(gifBytes))},
		} {
			got := content.Attachments[i]
			assert.Equal(t, messagePath(id, "parts/"+got.PartID), got.URL)
			want.PartID, want.URL = got.PartID, got.URL
			assert.Equal(t, want, got)
		}
	})

	// Of two HTML bodies, e.g. a list's footer after the message, each adds
	// what it leaves out and shows: the first's remote image is offered,
	// and its logo is no download.
	t.Run("two bodies", func(t *testing.T) {
		readContent(t, api, member, ids["m4"])
		// The emulator joins a message's HTML bodies, so the rows are
		// rewritten into the shape a mail app sends.
		_, err := deployment.DB.Exec(t.Context(), `UPDATE message_parts SET media_type = CASE media_type
			WHEN 'text/plain' THEN 'text/html' WHEN 'multipart/alternative' THEN 'multipart/mixed'
			WHEN 'multipart/mixed' THEN 'multipart/related' ELSE media_type END
			WHERE message_id = $1`, ids["m4"])
		require.NoError(t, err)

		content := readContent(t, api, member, ids["m4"])

		require.Len(t, content.Bodies, 2)
		assert.Equal(t, "blocked", content.Remote)
		assert.Empty(t, content.Attachments)
	})

	// A message with nothing to show still answers lists, which a client
	// reads without asking whether they are there.
	t.Run("a file alone", func(t *testing.T) {
		content := readContent(t, api, member, ids["m3"])

		assert.NotNil(t, content.Bodies, "a list, not null")
		assert.Empty(t, content.Bodies)
		assert.Equal(t, "none", content.Remote)
		assert.Len(t, content.Attachments, 1)
	})

	// The body is the sanitized document: no script, its inline image by
	// the part's URL, and remote images only when asked for.
	t.Run("body", func(t *testing.T) {
		blocked, blockedHTML := load(t, api, member, body.URL, "iframe")
		allowed, allowedHTML := load(t, api, member, *body.RemoteURL, "iframe")

		require.Equal(t, http.StatusOK, blocked.StatusCode, blockedHTML)
		assert.Contains(t, blockedHTML, "<p>Hello</p>")
		assert.NotContains(t, blockedHTML, "alert")
		assert.NotContains(t, blockedHTML, "tracker.example")
		assert.Equal(t, "text/html; charset=utf-8", blocked.Header.Get("Content-Type"))
		assert.Contains(t, blocked.Header.Get("Content-Security-Policy"), "img-src 'self'")
		assert.NotContains(t, blocked.Header.Get("Content-Security-Policy"), "https:")
		require.Equal(t, http.StatusOK, allowed.StatusCode, allowedHTML)
		assert.Contains(t, allowedHTML, "https://tracker.example/p.gif")
		assert.Contains(t, allowed.Header.Get("Content-Security-Policy"), "https:")

		_, source, _ := strings.Cut(blockedHTML, `<img src="`)
		source, _, _ = strings.Cut(source, `"`)
		image, logo := load(t, api, member, source, "image")
		require.Equal(t, http.StatusOK, image.StatusCode, logo)
		assert.Equal(t, logoBytes, logo)
		assert.Equal(t, "image/png", image.Header.Get("Content-Type"))
		assert.Equal(t, "inline; filename=logo.png", image.Header.Get("Content-Disposition"))
		assert.Equal(t, "nosniff", image.Header.Get("X-Content-Type-Options"))
	})

	// A file is fetched on its first download and kept. An HTML file is
	// sent as the sender's type, so the headers keep a browser from running
	// it as a page of amplop's.
	t.Run("download", func(t *testing.T) {
		first, pdf := load(t, api, member, partURLs["report.pdf"], "empty")
		fetched := asked()
		_, again := load(t, api, member, partURLs["report.pdf"], "document")
		page, html := load(t, api, member, partURLs["page.html"], "document")
		storedPage, storedHTML := load(t, api, member, partURLs["page.html"], "document")

		require.Equal(t, http.StatusOK, first.StatusCode, pdf)
		assert.Equal(t, pdfBytes, pdf)
		assert.Equal(t, pdfBytes, again)
		assert.Equal(t, "application/pdf", first.Header.Get("Content-Type"))
		assert.Equal(t, "attachment; filename=report.pdf", first.Header.Get("Content-Disposition"))
		assert.Equal(t, fetched+1, asked(), "only the HTML file's first download asked Gmail")
		for _, got := range []answer{page, storedPage} {
			require.Equal(t, http.StatusOK, got.StatusCode)
			assert.Equal(t, "text/html", got.Header.Get("Content-Type"))
			assert.Equal(t, "attachment; filename=page.html", got.Header.Get("Content-Disposition"))
			assert.Equal(t, "nosniff", got.Header.Get("X-Content-Type-Options"))
			assert.Equal(t, "sandbox; default-src 'none'", got.Header.Get("Content-Security-Policy"))
		}
		assert.Equal(t, pageBytes, html)
		assert.Equal(t, pageBytes, storedHTML)
	})

	// Each address answers only what the view offers there, only to the
	// browser loads it is for, and only to the message's member.
	t.Run("refused", func(t *testing.T) {
		other := deployment.Admin(t)
		_, pagePlace, _ := strings.Cut(partURLs["page.html"], "/parts/")
		for name, c := range map[string]struct {
			client     *http.Client
			path, dest string
			status     int
			problem    string
		}{
			"an HTML file as a body":                {member, messagePath(id, "bodies/"+pagePlace), "iframe", http.StatusNotFound, "message-part-not-found"},
			"the plain alternative nobody is shown": {member, messagePath(id, "parts/0.0.0"), "empty", http.StatusNotFound, "message-part-not-found"},
			"a part the message has not":            {member, messagePath(id, "parts/0.99"), "empty", http.StatusNotFound, "message-part-not-found"},
			"a part's place ill written":            {member, messagePath(id, "parts/0.01"), "empty", http.StatusUnprocessableEntity, "validation-error"},
			"a body's place ill written":            {member, messagePath(id, "bodies/1"), "iframe", http.StatusUnprocessableEntity, "validation-error"},
			"a body as an image":                    {member, body.URL, "image", http.StatusForbidden, "fetch-destination-refused"},
			"a body as a page":                      {member, body.URL, "document", http.StatusForbidden, "fetch-destination-refused"},
			"a body as a fetch":                     {member, body.URL, "empty", http.StatusForbidden, "fetch-destination-refused"},
			"a part in a frame":                     {member, partURLs["report.pdf"], "iframe", http.StatusForbidden, "fetch-destination-refused"},
			"another member's message":              {other, messagePath(id, "content"), "empty", http.StatusNotFound, "message-not-found"},
			"another member's body":                 {other, body.URL, "iframe", http.StatusNotFound, "message-not-found"},
			"another member's part":                 {other, partURLs["report.pdf"], "empty", http.StatusNotFound, "message-not-found"},
		} {
			t.Run(name, func(t *testing.T) {
				got, raw := load(t, api, c.client, c.path, c.dest)

				require.Equal(t, c.status, got.StatusCode, raw)
				problem, _ := problemOf(t, []byte(raw))
				assert.Equal(t, "/api/v0/problems/"+c.problem, problem)
			})
		}
	})

	// A file is stored before its row names it, so a store that fails
	// leaves the row naming nothing.
	t.Run("a file with a read-only content folder", func(t *testing.T) {
		readOnly := startReadOnly(t, deployment)
		request := jsonRequest(t, http.MethodGet, readOnly.URL.String()+partURLs["spare.gif"], "")
		request.Header.Set("Sec-Fetch-Dest", "empty")

		got, raw := sendRequest(t, member, servertest.ExpectStatus(request, http.StatusInternalServerError))

		require.Equal(t, http.StatusInternalServerError, got, string(raw))
		var unnamed bool
		require.NoError(t, deployment.DB.QueryRow(t.Context(),
			"SELECT blob_id IS NULL FROM message_parts WHERE message_id = $1 AND media_type = 'image/gif'", id).Scan(&unnamed))
		assert.True(t, unnamed, "the row names no content")
	})

	// A first download waits on Gmail no longer than its request has.
	t.Run("a file with Gmail slow", func(t *testing.T) {
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: time.Second})
		held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
		request := jsonRequest(t, http.MethodGet, short.URL.String()+partURLs["spare.gif"], "")
		request.Header.Set("Sec-Fetch-Dest", "empty")
		answered := sendAway(member, servertest.ExpectStatus(request, http.StatusServiceUnavailable))
		held.Accepted(t)
		// Past the copy's 1-second request.
		time.Sleep(1500 * time.Millisecond)
		held.Release(t)
		got := <-answered

		require.NoError(t, got.err)
		assert.Equal(t, http.StatusServiceUnavailable, got.status)
	})

	// Content the store can't give any more is fetched and stored again
	// under the ID its row names, whichever way a member asks for it.
	for name, gone := range spoilContent {
		for opened, c := range map[string]struct {
			kind, mediaType string
			open            func(t *testing.T)
		}{
			"the view": {"text", "text/html", func(t *testing.T) {
				assert.Equal(t, content, readContent(t, api, member, id))
			}},
			"the body": {"text", "text/html", func(t *testing.T) {
				got, raw := load(t, api, member, body.URL, "iframe")
				require.Equal(t, http.StatusOK, got.StatusCode, raw)
				assert.Contains(t, raw, "<p>Hello</p>")
			}},
			"a file": {"attachment", "application/pdf", func(t *testing.T) {
				got, raw := load(t, api, member, partURLs["report.pdf"], "empty")
				require.Equal(t, http.StatusOK, got.StatusCode, raw)
				assert.Equal(t, pdfBytes, raw)
			}},
		} {
			t.Run("content "+name+" behind "+opened, func(t *testing.T) {
				// Given stored content that is gone, spoiled while no job
				// runs: indexing the message, which the case before fetched
				// again, reads its text too, and would log a second warning.
				deployment.WaitForJobs(t)
				ref := messagecontent.Ref{Account: account, ID: blobOf(t, deployment, id, c.kind, c.mediaType)}
				warned := readFailureWarnings(api, id, ref.ID)
				gone.spoil(t, contentFile(t, api, ref))

				// When a member opens it.
				c.open(t)

				// Then they get it, it is stored whole under its ID, and one
				// warning names a file that can't be read, none a missing one.
				restored, err := contentStore(t, deployment, api).Get(t.Context(), ref)
				require.NoError(t, err)
				defer restored.Close()
				_, err = io.Copy(io.Discard, restored)
				require.NoError(t, err)
				if gone.warns {
					warned++
				}
				assert.Equal(t, warned, readFailureWarnings(api, id, ref.ID))
			})
		}
	}

	// A copy in any role on an empty folder, e.g. where a disk is not
	// mounted, says so once at its start.
	const emptyWarning = `level=WARN msg="the content folder is empty, but the database names content in it; check that its disk is mounted" folder=`
	for name, role := range everyRole {
		t.Run("an empty content folder in the role "+name, func(t *testing.T) {
			// Given a database that names content, an empty folder, and no job
			// left, which a copy on that folder would run without the content.
			deployment.WaitForJobs(t)
			empty := t.TempDir()

			// When a copy starts on that folder.
			other := deployment.StartCopy(t, servertest.CopyOptions{Role: role, Settings: map[string]string{
				"AMPLOP_CONTENT_FOLDER": empty, "AMPLOP_WORKER_NAME": "other",
			}})
			// Stopped before the next subtest saves a job.
			other.Stop(t)

			// Then it warns once.
			assert.Equal(t, 1, strings.Count(other.Logs(), emptyWarning+empty))
		})
	}

	// A copy on the folder that holds the content does not say that it is
	// empty.
	t.Run("the deployment's content folder", func(t *testing.T) {
		// Given a database that names content.
		// When a copy starts on the folder that holds it.
		same := deployment.StartCopy(t, servertest.CopyOptions{})

		// Then it does not warn, as the first copy did not on a new database.
		assert.NotContains(t, same.Logs(), emptyWarning)
		assert.NotContains(t, api.Logs(), emptyWarning, "a new deployment, whose database names no content")
	})

	// A disk that can't read one account's folder costs that content, not
	// the start.
	t.Run("a content folder that can't be listed", func(t *testing.T) {
		// Given a folder in which one account's can't be read.
		dir := t.TempDir()
		require.NoError(t, os.MkdirAll(filepath.Join(dir, syncedFolder), 0o700))
		require.NoError(t, os.Mkdir(filepath.Join(dir, syncedFolder, "1"), 0))

		// When a copy starts on it.
		unlisted := deployment.StartCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_CONTENT_FOLDER": dir}})

		// Then it runs, and says that the folder can't be listed, not that it
		// is empty.
		assert.Equal(t, 1, strings.Count(unlisted.Logs(), `level=WARN msg="stored message content can't be listed"`))
		assert.NotContains(t, unlisted.Logs(), "the content folder is empty")
	})

	// Without a Google client, what is stored is read as before, and only
	// what has to come from Gmail is refused.
	t.Run("without Gmail", func(t *testing.T) {
		noGmail := deployment.StartCopy(t, servertest.CopyOptions{Settings: map[string]string{
			"AMPLOP_GOOGLE_CLIENT_ID": "", "AMPLOP_GOOGLE_CLIENT_SECRET": "", "AMPLOP_GOOGLE_BASE_URL": "",
		}})

		assert.Equal(t, content, readContent(t, noGmail, member, id))
		for path, dest := range map[string]string{body.URL: "iframe", partURLs["report.pdf"]: "empty"} {
			got, raw := load(t, noGmail, member, path, dest)
			assert.Equal(t, http.StatusOK, got.StatusCode, raw)
		}
		for name, c := range map[string]struct {
			path, dest string
			status     int
			problem    string
		}{
			"a message not stored":                 {messagePath(ids["m2"], "content"), "empty", http.StatusConflict, "gmail-not-configured"},
			"its body":                             {messagePath(ids["m2"], "bodies/0"), "iframe", http.StatusConflict, "gmail-not-configured"},
			"its part, which no view named":        {messagePath(ids["m2"], "parts/0"), "empty", http.StatusNotFound, "message-part-not-found"},
			"a stored message's file never opened": {partURLs["spare.gif"], "empty", http.StatusConflict, "gmail-not-configured"},
		} {
			t.Run(name, func(t *testing.T) {
				got, raw := load(t, noGmail, member, c.path, c.dest)

				require.Equal(t, c.status, got.StatusCode, raw)
				problem, _ := problemOf(t, []byte(raw))
				assert.Equal(t, "/api/v0/problems/"+c.problem, problem)
			})
		}
	})

	// A file is sent past the time its request has for its work, so a slow
	// connection still gets the whole of a large one.
	t.Run("slow download", func(t *testing.T) {
		const requestTime = time.Second
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: requestTime})
		// Far more than the connection's buffers hold while nobody reads.
		large := bytes.Repeat([]byte(pdfBytes), 2<<20)
		ref := messagecontent.Ref{Account: account, ID: blobOf(t, deployment, id, "attachment", "application/pdf")}
		require.NoError(t, contentStore(t, deployment, api).Put(t.Context(), ref, bytes.NewReader(large)))
		request, err := http.NewRequest(http.MethodGet, short.URL.String()+partURLs["report.pdf"], nil)
		require.NoError(t, err)

		// The kit's client reads an answer whole before it returns it.
		resp, err := (&http.Client{Jar: member.Jar}).Do(request)
		require.NoError(t, err)
		defer resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
		time.Sleep(requestTime)
		got, err := io.ReadAll(resp.Body)

		require.NoError(t, err)
		assert.Len(t, got, len(large))
	})

	// An account disconnected while a first download is at Gmail is gone,
	// not a provider that fails: Gmail refuses the access token the
	// download took before.
	t.Run("a file of an account disconnected meanwhile", func(t *testing.T) {
		// Given a first download, which reads the message and then the file,
		// held at the message.
		held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
		request := jsonRequest(t, http.MethodGet, api.URL.String()+partURLs["spare.gif"], "")
		request.Header.Set("Sec-Fetch-Dest", "empty")
		answered := sendAway(member, request)
		held.Accepted(t)

		// When the member disconnects the account, whose job ends amplop's
		// access at Google, and the download goes on to the file.
		disconnect(t, api, member, account)
		deployment.WaitForJobs(t)
		held.Release(t)
		got := <-answered

		// Then the message is gone.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusNotFound, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/message-not-found", problem)
	})
}

// A text body is clipped in the view and whole at its URL, and an HTML body
// Gmail sends by attachmentId is read in the sender's charset. The subtests
// share one deployment, each with a message of its own.
func TestMessageContentLong(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	// Past the 102 KiB a view gives, in characters of three bytes, so the
	// limit falls inside one.
	text := strings.Repeat("€", 40_000)
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Text", Body: text},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "HTML", Raw: longLatin1()},
			{ID: "m3", Mailbox: alex, From: "blair@example.com", Subject: "Short", Raw: mimeMessage("Short", "alternative",
				mimePart("Short", "Content-Type: text/plain; charset=ISO-8859-1"),
				mimePart(base64.StdEncoding.EncodeToString([]byte("<p>Caf\xe9</p>")), "Content-Type: text/html; charset=ISO-8859-1", "Content-Transfer-Encoding: base64"))},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	ids := messageIDs(t, deployment, account)

	t.Run("text", func(t *testing.T) {
		content := readContent(t, api, member, ids["m1"])
		require.Len(t, content.Bodies, 1)
		whole, raw := load(t, api, member, content.Bodies[0].URL, "empty")

		assert.Equal(t, []contentAttachment{}, content.Attachments)
		assert.True(t, content.Bodies[0].Clipped)
		assert.Equal(t, strings.Repeat("€", (102<<10)/3), *content.Bodies[0].Text)
		require.Equal(t, http.StatusOK, whole.StatusCode)
		assert.Equal(t, text, strings.TrimSpace(raw))
		assert.Equal(t, "text/plain; charset=utf-8", whole.Header.Get("Content-Type"))

		// Only an HTML body is a document.
		asHTML, raw := load(t, api, member, messagePath(ids["m1"], "bodies/"+content.Bodies[0].PartID), "iframe")
		assert.Equal(t, http.StatusNotFound, asHTML.StatusCode, raw)
	})

	t.Run("html", func(t *testing.T) {
		content := readContent(t, api, member, ids["m2"])
		require.Len(t, content.Bodies, 1)
		shown, raw := load(t, api, member, content.Bodies[0].URL, "iframe")

		require.Equal(t, http.StatusOK, shown.StatusCode, raw)
		assert.Contains(t, raw, longLatin1Words)
		// One request: the body came apart from its message, once.
		assert.Equal(t, 1, deployment.Gmail.Requests(http.MethodGet, messagesPath+"/m2/attachments/long-text-html"))

		// Lost, then downloaded rather than shown, it is converted again.
		ref := messagecontent.Ref{Account: account, ID: blobOf(t, deployment, ids["m2"], "text", "text/html")}
		require.NoError(t, contentStore(t, deployment, api).Delete(t.Context(), []messagecontent.Ref{ref}))
		_, file := load(t, api, member, messagePath(ids["m2"], "parts/"+content.Bodies[0].PartID), "empty")
		assert.Contains(t, file, longLatin1Words)
	})

	// Text Gmail converted to UTF-8, whose header still names the sender's
	// charset, is not converted again when it is lost and downloaded.
	t.Run("converted by Gmail", func(t *testing.T) {
		body := readContent(t, api, member, ids["m3"]).Bodies[0]
		ref := messagecontent.Ref{Account: account, ID: blobOf(t, deployment, ids["m3"], "text", "text/html")}
		require.NoError(t, contentStore(t, deployment, api).Delete(t.Context(), []messagecontent.Ref{ref}))

		_, file := load(t, api, member, messagePath(ids["m3"], "parts/"+body.PartID), "empty")

		assert.Equal(t, "<p>Café</p>", strings.TrimSpace(file))
	})
}

// longLatin1Words are words of [longLatin1]'s HTML, as a member reads them.
const longLatin1Words = "Résumé crème"

// longLatin1 returns a message whose HTML is long enough for the emulator
// to send it by attachmentId, as Gmail does, and written in ISO-8859-1
// with ASCII alone for its first kilobytes, so only the charset its header
// declares says what the bytes after them are. The words come before the
// rest of the text, which search reads only the start of.
func longLatin1() string {
	const filler = "ordinary words here "
	html := "<html><body><p>" + strings.Repeat(filler, 200) + "</p><p>R\xe9sum\xe9 cr\xe8me</p><p>" + strings.Repeat(filler, 20_000) + "</p></body></html>"
	return mimeMessage("HTML", "alternative",
		mimePart("Short plain text", "Content-Type: text/plain; charset=ISO-8859-1"),
		mimePart(base64.StdEncoding.EncodeToString([]byte(html)), "Content-Type: text/html; charset=ISO-8859-1", "Content-Transfer-Encoding: base64"))
}

// Opening a message whose content can't be had says why, and saves nothing,
// while a slow save is not a slow Gmail. The subtests run in order on one
// deployment; "access removed" stops the account.
func TestMessageContentRefused(t *testing.T) {
	t.Parallel()
	const alex = "alex@example.com"
	seed := googleemulator.Seed{
		Users: []googleemulator.User{{Email: alex, Name: "Alex"}},
		Messages: []googleemulator.Message{
			{ID: "m1", Mailbox: alex, From: "blair@example.com", Subject: "Refused", Body: "Hi"},
			{ID: "m2", Mailbox: alex, From: "blair@example.com", Subject: "Saved", Body: "Hi"},
		},
	}
	deployment := servertest.NewDeployment(t, servertest.Options{Gmail: &seed})
	api := deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.All})
	member := deployment.Member(t)
	account := connectGmail(t, deployment, api, member)
	deployment.WaitForJobs(t)
	ids := messageIDs(t, deployment, account)
	id := ids["m1"]
	// refused opens the message through server, requires status, and returns
	// the problem's type.
	refused := func(t *testing.T, server *servertest.Copy, status int) string {
		t.Helper()
		request := jsonRequest(t, http.MethodGet, server.URL.JoinPath(messagePath(id, "content")).String(), "")
		got, raw := sendRequest(t, member, servertest.ExpectStatus(request, status))
		require.Equal(t, status, got, string(raw))
		problem, _ := problemOf(t, raw)
		return strings.TrimPrefix(problem, "/api/v0/problems/")
	}

	for _, c := range []struct {
		name    string
		gmail   int
		status  int
		problem string
		// logged is what the request's log line holds of Gmail's answer, none
		// for a failure that is not amplop's.
		logged string
	}{
		{"gone at Gmail", http.StatusNotFound, http.StatusNotFound, "message-not-found", ""},
		{"access token refused once", http.StatusUnauthorized, http.StatusServiceUnavailable, "mail-provider-busy", "gmail api: 401"},
		{"refused by Gmail", http.StatusBadRequest, http.StatusBadGateway, "message-unreadable", "gmail api: 400"},
	} {
		t.Run(c.name, func(t *testing.T) {
			before := len(api.Logs())
			held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
			request := jsonRequest(t, http.MethodGet, api.URL.JoinPath(messagePath(id, "content")).String(), "")
			answered := sendAway(member, request)
			held.Answer(t, c.gmail)
			got := <-answered

			require.NoError(t, got.err)
			require.Equal(t, c.status, got.status, string(got.body))
			problem, _ := problemOf(t, got.body)
			assert.Equal(t, "/api/v0/problems/"+c.problem, problem)
			assert.Zero(t, partRows(t, deployment, id))
			cause := loggedCause(t, api.Logs()[before:], c.problem)
			if c.logged == "" {
				assert.Empty(t, cause)
				return
			}
			assert.Contains(t, cause, c.logged)
		})
	}

	t.Run("daily quota used up", func(t *testing.T) {
		// Given a Gmail that refuses the message for the Google project's
		// daily quota.
		before := len(api.Logs())
		held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
		request := jsonRequest(t, http.MethodGet, api.URL.JoinPath(messagePath(id, "content")).String(), "")

		// When the member opens it.
		answered := sendAway(member, request)
		held.Refuse(t, http.StatusForbidden, "dailyLimitExceeded")
		got := <-answered

		// Then the mail provider is busy, nothing is saved, and the log holds
		// Google's answer as the deploy guide says to search for it
		// (deploy/README.md, "What Google limits").
		require.NoError(t, got.err)
		require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/mail-provider-busy", problem)
		assert.Zero(t, partRows(t, deployment, id))
		assert.Contains(t, loggedCause(t, api.Logs()[before:], "mail-provider-busy"), "gmail api: 403 dailyLimitExceeded")
	})

	// Content is stored before the rows that name it, so a store that fails
	// leaves no row naming content it never got.
	t.Run("read-only content folder", func(t *testing.T) {
		readOnly := startReadOnly(t, deployment)

		assert.Equal(t, "internal-error", refused(t, readOnly, http.StatusInternalServerError))
		assert.Zero(t, partRows(t, deployment, id))
	})

	// Gmail slower than the budget is told apart from amplop running out of
	// time: a copy whose requests have 4 seconds keeps 3 for what follows
	// the fetch, so Gmail has 1.
	t.Run("busy", func(t *testing.T) {
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")

		problem := refused(t, short, http.StatusServiceUnavailable)
		held.Release(t)

		assert.Equal(t, "mail-provider-busy", problem)
		assert.Zero(t, partRows(t, deployment, id))
	})

	// Taking the access token stays within the budget too, which only the
	// time tells, as in "account state slow after a refused token".
	t.Run("access token slow", func(t *testing.T) {
		const requestTime = 4 * time.Second
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: requestTime})
		held := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)

		start := microtime.Now()
		problem := refused(t, short, http.StatusServiceUnavailable)
		took := time.Since(start)
		held.Release(t)

		assert.Equal(t, "mail-provider-busy", problem)
		assert.Zero(t, partRows(t, deployment, id))
		assert.Less(t, took, requestTime)
	})

	// A member who closes the message while Google is asked for an access
	// token ends their own request, which is no failure of Google's.
	t.Run("client left while the access token is renewed", func(t *testing.T) {
		// Given a copy that has kept no access token, and a message whose
		// loading waits for Google's token endpoint.
		fresh := deployment.StartCopy(t, servertest.CopyOptions{})
		held := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)
		ctx, leave := context.WithCancel(t.Context())
		request := jsonRequest(t, http.MethodGet, fresh.URL.JoinPath(messagePath(id, "content")).String(), "")
		answered := sendAway(member, request.WithContext(ctx))
		held.Accepted(t)

		// When the member leaves.
		leave()

		// Then the request's one line says so, at info, and does not blame
		// the mail provider.
		require.ErrorIs(t, (<-answered).err, context.Canceled)
		require.Eventually(t, func() bool { return strings.Contains(fresh.Logs(), "/content status=") },
			10*time.Second, 20*time.Millisecond, "the request left no line")
		assert.Regexp(t, `level=INFO msg=request method=GET path=\S+/content status=499 `, fresh.Logs())
		assert.NotContains(t, fresh.Logs(), "mail-provider-busy")
		assert.Equal(t, "refresh access token: context canceled", loggedCause(t, fresh.Logs(), "client-closed-request"))
	})

	// Asking for the account's state after a refused access token stays
	// within the budget too. Google's token endpoint not answering reads as
	// a busy provider either way, so only the time tells: the answer comes
	// while the request still has some.
	t.Run("account state slow after a refused token", func(t *testing.T) {
		// Given a message whose fetch is held at Gmail.
		const requestTime = 4 * time.Second
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: requestTime})
		held := deployment.Gmail.Hold(t, http.MethodGet, messagesPath+"/m1")
		start := microtime.Now()
		answered := sendAway(member, jsonRequest(t, http.MethodGet, short.URL.JoinPath(messagePath(id, "content")).String(), ""))
		held.Accepted(t)

		// When Gmail refuses its access token, and Google's token endpoint
		// does not answer.
		token := deployment.Gmail.Hold(t, http.MethodPost, tokenPath)
		held.Answer(t, http.StatusUnauthorized)
		got := <-answered
		took := time.Since(start)
		token.Release(t)

		// Then the provider is busy, in time.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/mail-provider-busy", problem)
		assert.Zero(t, partRows(t, deployment, id))
		assert.Less(t, took, requestTime)
	})

	// The budget ends with Gmail's answer: the save that follows, here
	// waiting for a sync write's lock, has the request's whole time.
	t.Run("slow save", func(t *testing.T) {
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		holder, err := deployment.DB.Begin(t.Context())
		require.NoError(t, err)
		defer func() { _ = holder.Rollback(context.Background()) }()
		_, err = holder.Exec(t.Context(), "SELECT 1 FROM sync_states WHERE connected_account_id = $1 FOR UPDATE", account)
		require.NoError(t, err)

		answered := sendAway(member, jsonRequest(t, http.MethodGet, short.URL.JoinPath(messagePath(ids["m2"], "content")).String(), ""))
		postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the save did not wait for the sync state")
		// Past the 1 second the copy's budget gives Gmail.
		time.Sleep(time.Second)
		require.NoError(t, holder.Rollback(t.Context()))
		got := <-answered

		require.NoError(t, got.err)
		assert.Equal(t, http.StatusOK, got.status, string(got.body))
	})

	// When recording that Google refused the account outlasts the budget,
	// the wait was amplop's own: the member is told that the server is
	// busy, not the provider, and the log names the step.
	t.Run("access removal not recorded in time", func(t *testing.T) {
		// Given the access removed at Google, a copy with the times of
		// "busy", which has kept no access token, and the account locked,
		// so amplop can't record the refusal.
		short := deployment.StartCopy(t, servertest.CopyOptions{RequestTimeout: 4 * time.Second})
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, account))
		holder := takeLocks(t, deployment, "SELECT 1 FROM connected_accounts WHERE id = $1 FOR UPDATE", account)

		// When the member opens a message not stored, and the record waits
		// past the budget.
		answered := sendAway(member, jsonRequest(t, http.MethodGet, short.URL.JoinPath(messagePath(id, "content")).String(), ""))
		postgrestest.WaitForLockBy(t, deployment.DB, "amplop api", "the refusal did not wait for the account")
		got := <-answered
		releaseGivenUp(t, deployment, holder)

		// Then the server is busy, and the log says in which step.
		require.NoError(t, got.err)
		require.Equal(t, http.StatusServiceUnavailable, got.status, string(got.body))
		problem, _ := problemOf(t, got.body)
		assert.Equal(t, "/api/v0/problems/service-busy", problem)
		assert.Contains(t, loggedCause(t, short.Logs(), "service-busy"), "provider budget ran out in a step of amplop's own: mark connected account needs reconnect: ")
		assert.Zero(t, partRows(t, deployment, id))
	})

	// Access the member removed at Google shows as Gmail refusing the access
	// token amplop still holds, and the request that meets it says the
	// account needs reconnecting.
	t.Run("access removed", func(t *testing.T) {
		deployment.Gmail.Revoke(t, storedRefreshToken(t, deployment, api, account))
		asked := deployment.Gmail.Requests(http.MethodGet, messagesPath+"/m1")

		problem := refused(t, api, http.StatusConflict)

		assert.Equal(t, "account-needs-reconnect", problem)
		assert.Equal(t, asked+1, deployment.Gmail.Requests(http.MethodGet, messagesPath+"/m1"), "Gmail refused the token")
	})

	// An account known to need reconnecting is refused without asking Gmail.
	t.Run("needs reconnect", func(t *testing.T) {
		asked := deployment.Gmail.Requests(http.MethodGet, messagesPath+"/m1")

		problem := refused(t, api, http.StatusConflict)

		assert.Equal(t, "account-needs-reconnect", problem)
		assert.Equal(t, asked, deployment.Gmail.Requests(http.MethodGet, messagesPath+"/m1"))
	})
}
