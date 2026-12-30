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
	return d.recoverAdmin(t, email, server.RecoveryOptions{}, input)
}

// RecoverAdminRemovingSystemEmail is [Deployment.RecoverAdmin] with the option
// --remove-system-email.
func (d *Deployment) RecoverAdminRemovingSystemEmail(t testing.TB, email, input string) (output string, err error) {
	t.Helper()
	return d.recoverAdmin(t, email, server.RecoveryOptions{RemoveSystemEmail: true}, input)
}

func (d *Deployment) recoverAdmin(t testing.TB, email string, options server.RecoveryOptions, input string) (output string, err error) {
	t.Helper()
	var written strings.Builder
	err = server.RecoverAdmin(t.Context(), databaseSettings(d.dbURL), email, options, strings.NewReader(input), &written, nil, d.Clock.Now)
	return written.String(), err
}
