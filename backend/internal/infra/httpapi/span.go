package httpapi

import (
	"fmt"
	"time"
)

// spanUnit is a unit [Span] writes a duration in.
type spanUnit struct {
	size time.Duration
	name string
}

// spanUnits are the units [Span] writes, largest first. The last, a
// second, divides every duration Span accepts.
var spanUnits = []spanUnit{
	{24 * time.Hour, "day"},
	{time.Hour, "hour"},
	{time.Minute, "minute"},
	{time.Second, "second"},
}

// Span returns d in words for a reader of the API reference, in the
// largest unit from seconds to days that divides d exactly, singular for
// one: "1 minute", "15 minutes", "1 day" for 24 hours, "90 days".
// It panics when d is not a positive whole number of seconds.
func Span(d time.Duration) string {
	// Callers pass constants, e.g. a limit's lifetime, so a wrong one fails
	// when the API is built, e.g. in every server test, instead of printing
	// a bad phrase into the contract.
	if d <= 0 || d%time.Second != 0 {
		panic(fmt.Sprintf("httpapi: Span takes a positive whole number of seconds, not %v", d))
	}

	var unit spanUnit
	for _, unit = range spanUnits {
		if d%unit.size == 0 {
			break
		}
	}

	count := d / unit.size
	if count == 1 {
		return "1 " + unit.name
	}
	return fmt.Sprintf("%d %ss", count, unit.name)
}
