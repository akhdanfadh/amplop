package apitests

import (
	"bytes"
	"net/http"
	"net/mail"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// Saving the system email settings records an audit event at the
// deployment clock's time.
func TestSystemEmailSaveAudited(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	deployment.Clock.Advance(30 * time.Minute)

	useMailServer(t, api, deployment.Admin(t))

	var occurred time.Time
	err := deployment.DB.QueryRow(t.Context(), "SELECT occurred_at FROM audit_events WHERE action = 'system-email-saved' ORDER BY id DESC LIMIT 1").Scan(&occurred)
	require.NoError(t, err)
	assert.Equal(t, deployment.Clock.Now(), occurred.UTC())
}

// The test message is dated by the deployment's clock.
func TestSystemEmailTestMessageDate(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	api := deployment.StartCopy(t, servertest.CopyOptions{})
	admin := deployment.Admin(t)
	deployment.Clock.Advance(30 * time.Minute)
	mailServer := useMailServer(t, api, admin)

	resp := post(t, admin, api.URL.JoinPath("/api/v0/system-email/test-message").String(), `{"recipient":"kate@example.org"}`)
	require.Equal(t, http.StatusOK, resp.StatusCode)

	require.Len(t, mailServer.Messages(), 1)
	message, err := mail.ReadMessage(bytes.NewReader(mailServer.Messages()[0].Data))
	require.NoError(t, err)
	date, err := message.Header.Date()
	require.NoError(t, err)
	// A Date header has whole seconds (RFC 5322, section 3.3).
	assert.Equal(t, deployment.Clock.Now().Truncate(time.Second), date.UTC())
}
