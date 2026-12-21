// Package duration writes a duration in words.
package duration

import (
	"fmt"
	"time"
)

const day = 24 * time.Hour

// unit is a unit [Words] writes a duration in.
type unit struct {
	size time.Duration
	name string
}

// units are the units [Words] writes, largest first. The last, a
// second, divides every duration Words accepts.
var units = []unit{
	{day, "day"},
	{time.Hour, "hour"},
	{time.Minute, "minute"},
	{time.Second, "second"},
}

// Words returns d in words, in the largest unit from seconds to days that
// divides d exactly, singular for one, and in hours when under two days:
// "1 minute", "15 minutes", "24 hours", "2 days", "90 days".
// It panics when d is not a positive whole number of seconds.
func Words(d time.Duration) string {
	// Callers pass constants, e.g. a limit's lifetime, so a wrong one panics
	// in every test that reaches the call instead of printing a bad phrase.
	if d <= 0 || d%time.Second != 0 {
		panic(fmt.Sprintf("duration: Words takes a positive whole number of seconds, not %v", d))
	}

	var u unit
	for _, u = range units {
		// "24 hours" names a deadline more plainly than "1 day".
		if u.size == day && d < 2*day {
			continue
		}
		if d%u.size == 0 {
			break
		}
	}

	count := d / u.size
	if count == 1 {
		return "1 " + u.name
	}
	return fmt.Sprintf("%d %ss", count, u.name)
}
