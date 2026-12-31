package servertest

import (
	"strings"
	"testing"

	"amplop/internal/server"
)

// EndMaintenance runs amplop end-maintenance on the deployment's database and
// clock and returns what the command wrote, and its error.
func (d *Deployment) EndMaintenance(t testing.TB) (string, error) {
	t.Helper()
	var written strings.Builder
	err := server.EndMaintenance(t.Context(), databaseSettings(d.dbURL), &written, d.Clock.Now)
	return written.String(), err
}
