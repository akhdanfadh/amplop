package servertest

import (
	"strings"
	"testing"

	"amplop/internal/infra/postgres/postgrestest"
	"amplop/internal/server"
)

// Backup backs the deployment's database up and returns the function that
// loads the backup over it, as [postgrestest.Backup] does. Stop every copy
// before the load.
func (d *Deployment) Backup(t testing.TB) (restore func(t testing.TB)) {
	t.Helper()
	return postgrestest.Backup(t, d.dbURL)
}

// RecordRestore runs amplop record-restore on the deployment's database and
// clock and returns what the command wrote, and its error.
func (d *Deployment) RecordRestore(t testing.TB) (string, error) {
	t.Helper()
	var written strings.Builder
	err := server.RecordRestore(t.Context(), databaseSettings(d.dbURL), &written, d.Clock.Now)
	return written.String(), err
}
