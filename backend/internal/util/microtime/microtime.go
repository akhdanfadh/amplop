// Package microtime is amplop's clock: the real time at the precision
// PostgreSQL stores, whole microseconds.
//
// DESIGN: Go's clock has nanoseconds on Linux and PostgreSQL keeps
// microseconds, so a time read from Go's clock differs from its own
// stored copy by up to 999 ns, and on macOS, whose clock has no such
// digits, nothing shows it. amplop reads its clock here, so a time and
// its stored copy are equal on every machine. backend/.golangci.yml
// refuses [time.Now] everywhere else.
package microtime

import "time"

// Now returns the real time cut to the whole microsecond. Like [time.Now],
// it is in the local zone and carries Go's monotonic reading; its UTC()
// drops both.
func Now() time.Time {
	return cut(time.Now()) //nolint:forbidigo // This is amplop's clock.
}

// cut returns t without its digits below the microsecond.
func cut(t time.Time) time.Time {
	// Add keeps Go's monotonic reading, which Truncate drops, so a
	// deadline or an elapsed time counted from a reading does not follow
	// the machine's clock when it is set. Each reading moves back by its
	// own cut, so the time between two readings is right to within a
	// microsecond, and two readings less than a microsecond apart can
	// compare in either order.
	return t.Add(-time.Duration(t.Nanosecond() % 1000))
}
