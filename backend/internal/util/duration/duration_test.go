package duration

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

// A duration reads in the largest unit that divides it exactly, singular
// for one, and in hours under two days.
func TestWords(t *testing.T) {
	for _, c := range []struct {
		in   time.Duration
		want string
	}{
		{time.Second, "1 second"},
		{15 * time.Second, "15 seconds"},
		{90 * time.Second, "90 seconds"},
		{time.Minute, "1 minute"},
		{15 * time.Minute, "15 minutes"},
		{90 * time.Minute, "90 minutes"},
		{time.Hour, "1 hour"},
		{36 * time.Hour, "36 hours"},
		{24 * time.Hour, "24 hours"},
		{48 * time.Hour, "2 days"},
		{90 * 24 * time.Hour, "90 days"},
	} {
		t.Run(c.want, func(t *testing.T) {
			assert.Equal(t, c.want, Words(c.in))
		})
	}
}

// A duration no whole second divides, zero, or a negative one panics.
func TestWordsPanics(t *testing.T) {
	for _, in := range []time.Duration{0, -time.Second, time.Nanosecond, 1500 * time.Millisecond} {
		t.Run(in.String(), func(t *testing.T) {
			assert.Panics(t, func() { Words(in) })
		})
	}
}
