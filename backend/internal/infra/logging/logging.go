// Package logging builds amplop's loggers, adds request_id to lines logged with
// a request's context, and keeps the text of Go's standard logger out of the
// log.
//
// DESIGN: cmd/amplop builds one root logger with [New], and package server
// passes it to httpapi and to each area's New, which hands it to every
// service that logs, so a line logged with a request's context carries its
// request_id wherever it is written. Alternatives were exporting httpapi's wrapper,
// which would make features depend on the HTTP package for a logging rule,
// and wrapping loggers inside httpapi.New, which runs after the areas have
// built the services. The logger stays a dependency passed in, not a
// context value, so tests can hand a service its own; only the request ID
// travels in the context. The level stays slog's default, Info, until
// something logs at Debug.
package logging

import (
	"context"
	"fmt"
	"io"
	"log"
	"log/slog"
	"runtime"
	"strings"
	"sync"
)

type requestIDKey struct{}

// New returns a logger that writes text lines to w at Info level and above,
// and adds request_id to every line logged with a context from
// [WithRequestID].
func New(w io.Writer) *slog.Logger {
	return slog.New(Handler(slog.NewTextHandler(w, nil)))
}

// Handler returns h wrapped to add request_id to every record logged with a
// context from [WithRequestID], e.g. to log JSON in tests.
func Handler(h slog.Handler) slog.Handler {
	return requestIDHandler{h}
}

// WithRequestID returns a copy of ctx carrying id, which loggers from [New]
// and [Handler] add to lines logged with it as request_id.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// requestIDHandler adds request_id to records logged with a context from
// [WithRequestID].
type requestIDHandler struct {
	slog.Handler
}

// Handle adds ctx's request ID, if any, to record and passes it on.
func (h requestIDHandler) Handle(ctx context.Context, record slog.Record) error {
	if id, ok := ctx.Value(requestIDKey{}).(string); ok {
		record.AddAttrs(slog.String("request_id", id))
	}
	return h.Handler.Handle(ctx, record)
}

// WithAttrs returns the handler with attrs added, still adding request_id.
func (h requestIDHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	// The embedded method would return the bare inner handler and drop
	// request_id.
	return requestIDHandler{h.Handler.WithAttrs(attrs)}
}

// WithGroup returns the handler with group name opened, still adding
// request_id.
func (h requestIDHandler) WithGroup(name string) slog.Handler {
	// The embedded method would return the bare inner handler and drop
	// request_id.
	return requestIDHandler{h.Handler.WithGroup(name)}
}

// WithholdStandard makes Go's standard logger, for the whole process, log to
// logger only the file and line that wrote, e.g. net/http/transport.go:2668,
// once for each, and nothing of its text.
//
// DESIGN: only libraries write there, and what they write may quote a server,
// e.g. net/http's client on text a server sends unasked, which it has no
// setting for. A server can also cause as many lines as it likes, e.g. with
// HTTP/2 frames of an unknown type. Dropping all of it would hide that a
// library had something to say, and picking the harmless lines would rest on
// their words.
func WithholdStandard(logger *slog.Logger) {
	log.SetOutput(&withheld{logger: logger})
}

// withheld is the standard logger's output under [WithholdStandard].
type withheld struct {
	logger *slog.Logger
	seen   sync.Map // each file and line logged so far
}

// Write logs where the line was written, unless it did before. It reads the
// place from the call stack and never from line, so no setting of the
// standard logger can put a library's text in the log.
func (w *withheld) Write(line []byte) (int, error) {
	callers := make([]uintptr, 16)
	frames := runtime.CallersFrames(callers[:runtime.Callers(2, callers)])
	// The first caller outside log and log/slog is the one that wrote. Past
	// the last one Next returns an empty frame, which ends the loop too.
	frame, _ := frames.Next()
	for strings.HasPrefix(frame.Function, "log.") || strings.HasPrefix(frame.Function, "log/") {
		frame, _ = frames.Next()
	}
	source := fmt.Sprintf("%s:%d", frame.File, frame.Line)
	if _, seen := w.seen.LoadOrStore(source, nil); !seen {
		w.logger.WarnContext(context.Background(), "library log line withheld", "source", source)
	}
	return len(line), nil
}
