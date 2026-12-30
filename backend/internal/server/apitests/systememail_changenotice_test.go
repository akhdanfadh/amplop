package apitests

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/require"

	"amplop/internal/identity/systememail"
	"amplop/internal/server/servertest"
)

// noMailServer returns settings that point at port 1 on this machine, where
// nothing listens. Every test server listens on a port the system picks, from
// a range far above 1, so a send with these settings fails at connect.
func noMailServer() map[string]any {
	return plainSettings(systememail.Server{Host: "127.0.0.1", Port: 1, Security: systememail.SecurityNone})
}

// replaceSystemEmail saves settings through api, as the template's
// administrator.
func replaceSystemEmail(t *testing.T, deployment *servertest.Deployment, api *servertest.Copy, settings map[string]any) {
	t.Helper()
	status, body := saveSystemEmail(t, api, deployment.Admin(t), settings)
	require.Equal(t, http.StatusOK, status, "body: %s", body)
}
