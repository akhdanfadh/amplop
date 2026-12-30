package systememail

import (
	"time"
)

// FormatTime returns at as amplop's own emails write a time, in UTC. A job's
// saved input gives it in whatever zone it was read.
func FormatTime(at time.Time) string {
	return at.UTC().Format("2 January 2006 at 15:04 MST")
}
