package apitests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/servertest"
)

// The app's logs hold the server's and its workers' lines in amplop's text
// format, and serve has stopped once its test ends.
func TestLogs(t *testing.T) {
	t.Parallel()
	var app *servertest.App

	t.Run("app", func(t *testing.T) {
		app = servertest.Start(t, servertest.Options{})
		app.StartWorker(t)
		resp, err := app.Client.Get(app.URL.JoinPath("/api/v0/health").String())
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	})
	logs := app.Logs()

	assert.Regexp(t, `level=INFO msg=request method=GET path=/api/v0/health status=200 .*request_id=`, logs)
	assert.Contains(t, logs, `msg="DBOS launched"`)
	assert.Contains(t, logs, `msg="shutting down HTTP server"`)
	resp, err := http.Get(app.URL.JoinPath("/api/v0/health").String())
	if err == nil {
		resp.Body.Close()
	}
	assert.Error(t, err, "serve still answers after its test ended")
}
