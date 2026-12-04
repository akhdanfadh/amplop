package apitests

import (
	"bytes"
	"io"
	"mime/quotedprintable"
	"net/http"
	"net/mail"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// A member joins at the deployment clock's time: one who registers after the
// clock moved joins then, and the template's accounts joined a minute
// before the test's start, by the template's clock.
func TestMembersJoinedAt(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	template := deployment.Clock.Now().Add(-time.Minute)
	deployment.Clock.Advance(30 * time.Minute)

	register(t, deployment, api, admin, "kate@example.org")

	var members struct {
		Data struct {
			Members []struct {
				Email    string
				JoinedAt time.Time `json:"joinedAt"`
			}
		}
	}
	getJSON(t, admin, api.URL.JoinPath("/api/v0/members").String(), http.StatusOK, &members)
	joined := map[string]time.Time{}
	for _, m := range members.Data.Members {
		joined[m.Email] = m.JoinedAt
	}
	assert.Equal(t, map[string]time.Time{
		servertest.AdminEmail:  template,
		servertest.MemberEmail: template,
		"kate@example.org":     deployment.Clock.Now(),
	}, joined)
}

// register makes a member with email through a registration link on api,
// as a visitor does: admin opens registration on a tested mail server of
// the test's own, which receives the link.
func register(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, admin *http.Client, email string) {
	t.Helper()
	mailServer := useMailServer(t, api, admin)
	resp := post(t, admin, api.URL.JoinPath("/api/v0/system-email/test-message").String(), `{"recipient":"`+servertest.AdminEmail+`"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp = put(t, admin, api.URL.JoinPath("/api/v0/registration/settings").String(), `{"open":true}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	resp = post(t, deployment.Client, api.URL.JoinPath("/api/v0/registration/links").String(), `{"email":"`+email+`"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	// The link is the last message's; its secret follows #secret=.
	messages := mailServer.Messages()
	require.NotEmpty(t, messages)
	message, err := mail.ReadMessage(bytes.NewReader(messages[len(messages)-1].Data))
	require.NoError(t, err)
	body, err := io.ReadAll(quotedprintable.NewReader(message.Body))
	require.NoError(t, err)
	_, after, found := strings.Cut(string(body), "/register/complete#secret=")
	require.True(t, found, "the registration message has no link: %s", body)
	secret, _, _ := strings.Cut(after, "\n")

	resp = post(t, deployment.Client, api.URL.JoinPath("/api/v0/registration/links/redeem").String(),
		`{"secret":"`+strings.TrimSpace(secret)+`","email":"`+email+`","password":"kate's test password"}`)
	require.Equal(t, http.StatusCreated, resp.StatusCode)
}
