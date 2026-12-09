package apitests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"amplop/internal/server/servertest"
)

// The deployment's logs hold every copy's lines in amplop's text format,
// and each copy has stopped once its test ends.
func TestLogs(t *testing.T) {
	t.Parallel()
	var deployment *servertest.Deployment
	var api *servertest.Copy

	t.Run("deployment", func(t *testing.T) {
		deployment = servertest.NewDeployment(t, servertest.Options{})
		api = deployment.StartCopy(t, servertest.CopyOptions{})
		deployment.StartCopy(t, servertest.CopyOptions{Role: servertest.Worker})
		resp, err := deployment.Client.Get(api.URL.JoinPath("/api/v0/health").String())
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusOK, resp.StatusCode)
	})
	logs := deployment.Logs()

	assert.Regexp(t, `level=INFO msg=request method=GET path=/api/v0/health status=200 .*request_id=`, logs)
	assert.Contains(t, logs, `msg="DBOS launched"`)
	assert.Contains(t, logs, `msg="shutting down HTTP server"`)
	resp, err := http.Get(api.URL.JoinPath("/api/v0/health").String())
	if err == nil {
		resp.Body.Close()
	}
	assert.Error(t, err, "the copy still answers after its test ended")
}

// A copy's logs hold its own lines only; the deployment's hold every
// copy's.
func TestCopyLogs(t *testing.T) {
	t.Parallel()
	deployment := servertest.NewDeployment(t, servertest.Options{})
	copies := map[string]*servertest.Copy{
		"/api/v0/setup":        deployment.StartCopy(t, servertest.CopyOptions{}),
		"/api/v0/registration": deployment.StartCopy(t, servertest.CopyOptions{}),
	}
	// Each copy answers one path the other does not.
	for path, c := range copies {
		resp, err := deployment.Client.Get(c.URL.JoinPath(path).String())
		require.NoError(t, err)
		require.Equal(t, http.StatusOK, readAnswer(t, resp).StatusCode)
	}
	asked := func(path string) string { return "msg=request method=GET path=" + path + " " }

	for path, c := range copies {
		for other := range copies {
			if other != path {
				assert.NotContains(t, c.Logs(), asked(other), "a copy's logs hold another's request")
			}
		}
		assert.Contains(t, c.Logs(), asked(path))
		assert.Contains(t, deployment.Logs(), asked(path))
	}
}
