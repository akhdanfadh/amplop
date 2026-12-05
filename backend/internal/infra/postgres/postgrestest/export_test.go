package postgrestest

import (
	"testing"
	"time"
)

// TemplateName lets the package's external tests check the template that
// [Main] builds.
const TemplateName = templateName

// SetTimeLimit sets timeLimit, the time limit after which [Blocked],
// [WaitForLockBy], and [NotBlocked] fail an operation that neither ends
// nor waits for a lock, and [Receive] a wait for a value, to limit until t
// ends, so that a test of that failure ends quickly. PostgreSQL's
// lock_timeout, which [Main] set at start, stays.
func SetTimeLimit(t testing.TB, limit time.Duration) {
	before := timeLimit
	timeLimit = limit
	t.Cleanup(func() { timeLimit = before })
}

// DatabaseName returns the name of tmpl's database.
func DatabaseName(tmpl Template) string {
	return tmpl.name
}
