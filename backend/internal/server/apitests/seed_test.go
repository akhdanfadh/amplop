package apitests

import (
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/seed"
	"amplop/internal/server/servertest"
)

// Mail the seeding tool made is mail to amplop: its member signs in with the
// saved password and reads all of it, as a load test does. Its account asks
// for a reconnect, so amplop never tries to sync it, and no job waits that
// would index each message by itself.
func TestSeededMail(t *testing.T) {
	t.Parallel()

	// Given an empty database seeded with one member's mail, and a copy of
	// amplop on it.
	contentFolder := t.TempDir()
	deployment := servertest.NewDeployment(t, servertest.Options{Empty: true})
	var texts []seed.Text
	for i := range 100 {
		texts = append(texts, seed.Text{Subject: fmt.Sprint("Subject ", i), Body: strings.Repeat(fmt.Sprintf("word%d and more\n", i), 1+i%20)})
	}
	seeder, err := seed.New(deployment.DB, seed.Settings{
		ContentFolder: contentFolder, Commit: "test", Now: deployment.Clock.Now, Progress: io.Discard,
		Archive: seed.Source{SHA256: "of these texts", Read: func() ([]seed.Text, error) { return texts, nil }},
	})
	require.NoError(t, err)
	numbers := seed.Numbers{Members: 1, Messages: 40, Bytes: 5_000_000}
	require.NoError(t, seeder.Fill(t.Context(), numbers, seed.ArchiveWords))
	jobs := savedRows(t, deployment, "SELECT count(*) FROM dbos.workflow_status")
	password, err := os.ReadFile(filepath.Join(contentFolder, "seed-password"))
	require.NoError(t, err)
	api := deployment.StartCopy(t, servertest.CopyOptions{Settings: map[string]string{"AMPLOP_CONTENT_FOLDER": contentFolder}})
	member := deployment.Client

	// When the member signs in and opens every message in every place.
	signIn := post(t, member, api.URL.JoinPath("/api/v0/sessions").String(), `{"email":"member1@amplop.example","password":"`+string(password)+`"}`)
	require.Equal(t, http.StatusCreated, signIn.StatusCode)
	opened, attachments := map[string]bool{}, 0
	for _, place := range []string{"inbox", "sent", "all", "spam", "trash"} {
		conversations := listConversations(t, api, member, "place="+place)
		assert.NotEmpty(t, conversations, place)
		for _, conversation := range conversations {
			var read struct {
				Data struct{ Messages []struct{ ID string } }
			}
			getJSON(t, member, api.URL.JoinPath("/api/v0/conversations", conversation.ID.String()).String(), http.StatusOK, &read)
			for _, message := range read.Data.Messages {
				if opened[message.ID] {
					continue // In another place too.
				}
				opened[message.ID] = true
				content := readContent(t, api, member, message.ID)

				// Then each place has mail, each message shows its text, and
				// each attachment downloads with the bytes its size says.
				require.NotEmpty(t, content.Bodies, conversation.Subject)
				for _, body := range content.Bodies {
					if body.Type == "html" {
						shown, _ := load(t, api, member, body.URL, "iframe")
						assert.Equal(t, http.StatusOK, shown.StatusCode, conversation.Subject)
					} else {
						assert.NotEmpty(t, body.Text, conversation.Subject)
					}
				}
				for _, attachment := range content.Attachments {
					attachments++
					downloaded, bytes := load(t, api, member, attachment.URL, "document")
					assert.Equal(t, http.StatusOK, downloaded.StatusCode, attachment.Filename)
					assert.Len(t, bytes, int(attachment.Size), attachment.Filename)
				}
			}
		}
	}

	// Then that was all of the mail, the account waits for its member, and
	// nothing waits for a worker.
	assert.Len(t, opened, numbers.Messages)
	assert.Positive(t, attachments)
	listed := listAccounts(t, api, member)
	require.Len(t, listed, 1)
	assert.Equal(t, "needs-reconnect", listed[0].Status)
	assert.Zero(t, jobs)
}
