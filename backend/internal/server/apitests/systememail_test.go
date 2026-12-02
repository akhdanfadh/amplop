package apitests

import (
	"bytes"
	"net/http"
	"net/mail"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/servertest"
)

// The test message is dated by the server's clock.
func TestSystemEmailTestMessageDate(t *testing.T) {
	t.Parallel()
	app := servertest.Start(t, servertest.Options{})
	admin := app.Admin(t)
	app.Clock.Advance(30 * time.Minute)
	mailServer := useMailServer(t, app, admin)

	resp := post(t, admin, app.URL.JoinPath("/api/v0/system-email/test-message").String(), `{"recipient":"kate@example.org"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, mailServer.Messages(), 1)
	message, err := mail.ReadMessage(bytes.NewReader(mailServer.Messages()[0].Data))
	require.NoError(t, err)
	date, err := message.Header.Date()
	require.NoError(t, err)
	assert.Equal(t, app.Clock.Now(), date.UTC())
}
