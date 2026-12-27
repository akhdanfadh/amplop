package logging

import (
	"bytes"
	"io"
	"log"
	"log/slog"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// A line logged with a request's context carries its ID; others do not.
func TestRequestID(t *testing.T) {
	var out bytes.Buffer
	logger := New(&out)

	logger.InfoContext(WithRequestID(t.Context(), "req-1"), "with request")
	logger.InfoContext(t.Context(), "without request")

	lines := strings.Split(strings.TrimSpace(out.String()), "\n")
	require.Len(t, lines, 2)
	assert.Contains(t, lines[0], "request_id=req-1")
	assert.NotContains(t, lines[1], "request_id")
}

// Loggers derived with attributes or groups keep adding the ID, once. Inside
// a group it lands in the group, as slog places every record attribute.
func TestRequestIDDerived(t *testing.T) {
	var out bytes.Buffer
	ctx := WithRequestID(t.Context(), "req-2")

	New(&out).With("feature", "mail").WithGroup("send").InfoContext(ctx, "derived", "step", "dial")

	assert.Contains(t, out.String(), "feature=mail")
	assert.Contains(t, out.String(), "send.request_id=req-2")
	assert.Equal(t, 1, strings.Count(out.String(), "request_id="))
}

// [New] writes Info and above, as slog's text handler does by default.
func TestNewLevel(t *testing.T) {
	var out bytes.Buffer
	logger := New(&out)

	logger.DebugContext(t.Context(), "hidden")
	logger.InfoContext(t.Context(), "shown")

	assert.NotContains(t, out.String(), "hidden")
	assert.Contains(t, out.String(), "level=INFO msg=shown")
}

// [Handler] wraps any handler, e.g. JSON.
func TestHandler(t *testing.T) {
	var out bytes.Buffer

	slog.New(Handler(slog.NewJSONHandler(&out, nil))).InfoContext(WithRequestID(t.Context(), "req-3"), "json")

	assert.Contains(t, out.String(), `"request_id":"req-3"`)
}

// Of what a library writes to Go's standard logger, or through slog's default
// one, which writes there too, only the place is logged, once for each.
func TestWithholdStandard(t *testing.T) {
	// Given the standard logger under amplop's, until the test ends.
	before := log.Writer()
	t.Cleanup(func() { log.SetOutput(before) })
	var out bytes.Buffer
	WithholdStandard(New(&out))

	// When one place writes twice, and two others once.
	for range 2 {
		log.Print("secret text")
	}
	log.Print("secret text")
	slog.Default().WarnContext(t.Context(), "secret text")

	// Then there is a warning for each place, without the text.
	places := regexp.MustCompile(`level=WARN msg="library log line withheld" source=\S+/logging_test\.go:\d+\n`).FindAllString(out.String(), -1)
	assert.Len(t, places, 3)
	assert.Equal(t, strings.Join(places, ""), regexp.MustCompile(`(?m)^time=\S+ `).ReplaceAllString(out.String(), ""))
	assert.NotContains(t, out.String(), "secret")
}

// A library that writes to the standard logger's output itself is told that
// all of its text was taken, as [io.Writer] asks.
func TestWithholdStandardLength(t *testing.T) {
	// Given the standard logger under amplop's, until the test ends.
	before := log.Writer()
	t.Cleanup(func() { log.SetOutput(before) })
	WithholdStandard(New(io.Discard))

	// When
	n, err := io.WriteString(log.Writer(), "secret text")

	// Then
	require.NoError(t, err)
	assert.Equal(t, len("secret text"), n)
}

// Libraries with loggers of their own on the standard logger's output write
// to it at the same time, since only one logger's lines wait for each other.
// Only a run with the race detector sees places kept in a way not safe for
// that.
func TestWithholdStandardTogether(t *testing.T) {
	// Given several such loggers, until the test ends.
	before := log.Writer()
	t.Cleanup(func() { log.SetOutput(before) })
	var out bytes.Buffer
	WithholdStandard(New(&out))
	loggers := make([]*log.Logger, 8)
	for i := range loggers {
		loggers[i] = log.New(log.Writer(), "", 0)
	}

	// When all write at once, from one place.
	var writers sync.WaitGroup
	for _, logger := range loggers {
		writers.Go(func() {
			for range 100 {
				logger.Print("secret text")
			}
		})
	}
	writers.Wait()

	// Then there is one warning.
	assert.Equal(t, 1, strings.Count(out.String(), "library log line withheld"))
}
