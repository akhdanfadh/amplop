package postgrestest

import (
	"testing"
	"time"
)

// TemplateName lets the package's external tests check the template that
// [Main] builds.
const TemplateName = templateName

// SetLockWait bounds [WaitForLock] at wait until t ends, so that a test of
// its failure ends quickly.
func SetLockWait(t testing.TB, wait time.Duration) {
	before := lockWait
	lockWait = wait
	t.Cleanup(func() { lockWait = before })
}

// DatabaseName returns the name of tmpl's database.
func DatabaseName(tmpl Template) string {
	return tmpl.name
}
