package apitests

import (
	"fmt"
	"runtime"
	"strings"
	"sync"
	"testing"
)

// failureRecorder is a test that records its failures instead of failing,
// so a test can check that a check or a helper fails. Its other methods,
// e.g. Cleanup and Context, are the test's it wraps.
//
// FailNow, and Fatal and Fatalf with it, end the calling goroutine as a
// test's do, so a test calls what may stop through [record].
type failureRecorder struct {
	testing.TB

	mu       sync.Mutex
	failed   bool
	messages []string
}

// record calls f with a recorder wrapping t on a goroutine of its own and
// waits for it, so a FailNow ends f alone. It returns the recorder.
func record(t testing.TB, f func(testing.TB)) *failureRecorder {
	r := &failureRecorder{TB: t}
	done := make(chan struct{})
	go func() {
		defer close(done)
		f(r)
	}()
	<-done
	return r
}

func (r *failureRecorder) Helper() {}

func (r *failureRecorder) Fail() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed = true
}

func (r *failureRecorder) FailNow() {
	r.Fail()
	runtime.Goexit()
}

func (r *failureRecorder) Failed() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.failed
}

func (r *failureRecorder) Error(args ...any) {
	r.Errorf("%s", fmt.Sprintln(args...))
}

func (r *failureRecorder) Errorf(format string, args ...any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.failed = true
	r.messages = append(r.messages, fmt.Sprintf(format, args...))
}

func (r *failureRecorder) Fatal(args ...any) {
	r.Error(args...)
	runtime.Goexit()
}

func (r *failureRecorder) Fatalf(format string, args ...any) {
	r.Errorf(format, args...)
	runtime.Goexit()
}

// Messages returns every failure message recorded, joined by newlines.
func (r *failureRecorder) Messages() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.Join(r.messages, "\n")
}
