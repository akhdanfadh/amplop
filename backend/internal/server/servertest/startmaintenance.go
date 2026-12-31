package servertest

import (
	"strings"
	"testing"

	"amplop/internal/server"
)

// StartMaintenance runs amplop start-maintenance on the deployment's database
// and clock and returns what the command wrote, and its error.
func (d *Deployment) StartMaintenance(t testing.TB) (string, error) {
	t.Helper()
	var written strings.Builder
	err := server.StartMaintenance(t.Context(), databaseSettings(d.dbURL), &written, d.Clock.Now)
	return written.String(), err
}
