package servertest

import (
	"strings"
	"testing"

	"amplop/internal/server"
)

// RecoverAdmin runs amplop recover-admin for the administrator with email
// on the deployment's database and clock, as an operator piping input
// does, with no terminal. It returns what the command wrote and its error.
func (d *Deployment) RecoverAdmin(t testing.TB, email, input string) (output string, err error) {
	t.Helper()
	var written strings.Builder
	err = server.RecoverAdmin(t.Context(), databaseSettings(d.dbURL), email, strings.NewReader(input), &written, nil, d.Clock.Now)
	return written.String(), err
}
