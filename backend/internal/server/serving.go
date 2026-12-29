package server

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"sync/atomic"
	"time"

	"amplop/internal/infra/httpapi"
	"amplop/internal/util/microtime"
)

// errStoppedEarly ends a copy's work when a stop is asked for before the
// copy is ready.
var errStoppedEarly = errors.New("asked to stop before the copy was ready")

// serving answers on a copy's listener from the copy's first step to its
// stop: with the handler of a copy that is not ready, then, from
// [serving.untilStopped] on, with the copy's own.
type serving struct {
	// asked ends when a stop is asked for, e.g. by a signal.
	asked context.Context
	// work is the context [startServing] returns, which end ends. Both contexts
	// are kept here since the server and [serving.untilStopped] outlive the
	// call that was given them.
	work context.Context
	end  context.CancelCauseFunc
	// untie stops asked from ending work by itself.
	untie   func() bool
	handler atomic.Pointer[http.Handler]
	logger  *slog.Logger
	began   time.Time     // for the line that says the copy is ready
	stopped chan struct{} // closes once the server has stopped
	err     error         // the server's, set before stopped closes
}

// startServing answers on listener with notReady and returns at once, with the
// context of the copy's work: its start, its jobs, and its server, which lets
// requests in flight end. That context ends when the copy must stop its work,
// and its cause says why. A stop, which ends ctx, ends it at once until the
// copy is ready. So does a server that fails, as a copy no one can ask is of
// no use.
func startServing(ctx context.Context, listener net.Listener, notReady http.Handler, logger *slog.Logger) (*serving, context.Context) {
	s := &serving{asked: ctx, logger: logger, began: microtime.Now(), stopped: make(chan struct{})}
	s.work, s.end = context.WithCancelCause(context.WithoutCancel(ctx))
	s.untie = context.AfterFunc(ctx, func() { s.end(errStoppedEarly) })
	s.handler.Store(&notReady)
	go func() {
		defer close(s.stopped)
		// A request keeps the handler it began with, so none fails at the switch.
		current := func(w http.ResponseWriter, r *http.Request) { (*s.handler.Load()).ServeHTTP(w, r) }
		s.err = listen(s.work, listener, http.HandlerFunc(current), logger)
		s.end(s.err)
	}()
	return s, s.work
}

// untilStopped answers with api from now on: the copy is ready. It returns
// once a stop has been asked for, delay has passed, and the requests in
// flight have ended, or once the work ended for another reason. A copy whose
// stop was asked for or whose work ended before the call is never ready.
func (s *serving) untilStopped(api *httpapi.API, delay time.Duration) {
	defer s.stop() //nolint:errcheck // Run reads the same error from its own call.
	// From here on a stop no longer ends the work by itself. One asked for by
	// now came before the copy was ready, and may not have reached the work yet.
	s.untie()
	if s.asked.Err() != nil {
		s.end(errStoppedEarly)
	}
	// The work can also have ended by itself, e.g. as a lock of the copy was
	// lost, while the start still came to its end. The first cause stays.
	if s.work.Err() != nil {
		return
	}
	handler := api.Handler()
	s.handler.Store(&handler)
	s.logger.InfoContext(s.work, "amplop is ready", "duration", time.Since(s.began))

	select {
	case <-s.work.Done():
		return
	case <-s.asked.Done():
	}
	if delay == 0 {
		return
	}
	// 1. Say "not ready" first, so a proxy sends its next requests elsewhere.
	api.BeginStop()
	s.logger.InfoContext(s.work, "not ready from now on; stopping after the stop delay", "wait", delay)
	// 2. Serve on meanwhile, jobs included, unless a lock of the copy is
	// lost: another copy may run the jobs from then on, or a restore may begin.
	select {
	case <-s.work.Done():
	case <-time.After(delay):
	}
}

// stop ends the work, waits for the server to stop, and returns its error.
func (s *serving) stop() error {
	s.end(nil)
	<-s.stopped
	return s.err
}
